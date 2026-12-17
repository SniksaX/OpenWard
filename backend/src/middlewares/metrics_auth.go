package middlewares

import (
	"crypto/sha256"
	"crypto/subtle"
	"log"
	"net"
	"net/http"
	"strings"
	"unicode/utf8"

	"openward/src/metrics"
	"openward/src/utils"
)

// MetricsTokenMinLength is the minimum accepted METRICS_TOKEN length.
const MetricsTokenMinLength = 32

// MetricsToken returns token when it is long enough to be used or an empty
// string otherwise. The caller decides how to report a rejected value.
func MetricsToken(token string) string {
	if utf8.RuneCountInString(token) < MetricsTokenMinLength {
		return ""
	}
	return token
}

// MaxMetricsAllowedIPs is the maximum number of scraper IPs kept from
// METRICS_ALLOWED_IPS.
const MaxMetricsAllowedIPs = 16

// MetricsAuth allows a request when it carries the bearer token from a loopback
// or admin-zone RemoteAddr, and falls back to RequireAdminIP unchanged. Source
// addresses are read from RemoteAddr only; forwarded headers are not consulted
// on the token path.
func MetricsAuth(token string, next http.HandlerFunc) http.HandlerFunc {
	return MetricsAuthWithAllowed(token, nil, next)
}

// MetricsAuthWithAllowed is MetricsAuth with the additional scraper IPs from
// METRICS_ALLOWED_IPS. An allowed scraper IP gets access only through the
// bearer token path: it must present the token, never falls back to
// RequireAdminIP, and is denied without a token even if an admin IP is
// forwarded. Loopback and admin addresses keep their existing behaviour.
func MetricsAuthWithAllowed(token string, allowedIPs []string, next http.HandlerFunc) http.HandlerFunc {
	tokenHash := sha256.Sum256([]byte(token))
	allowed := make([]net.IP, 0, len(allowedIPs))
	for _, raw := range allowedIPs {
		if ip := net.ParseIP(strings.TrimSpace(raw)); ip != nil {
			allowed = append(allowed, ip)
		}
	}

	return func(w http.ResponseWriter, r *http.Request) {
		if metricsSourceAllowed(r.RemoteAddr, allowed) {
			if candidate, ok := metricsBearerToken(r.Header.Get("Authorization")); ok {
				candidateHash := sha256.Sum256([]byte(candidate))
				if subtle.ConstantTimeCompare(candidateHash[:], tokenHash[:]) == 1 {
					next.ServeHTTP(w, r)
					return
				}
			}
		}
		if metricsConfiguredScraperIP(r.RemoteAddr, allowed) {
			metrics.RecordDenied(metrics.DeniedMetricsToken)
			utils.WriteError(w, http.StatusForbidden, "Network Error: Unauthorized device IP. Only VPN Admins can access this system.")
			return
		}
		message, denied := adminIPDenial(r)
		if !denied {
			next.ServeHTTP(w, r)
			return
		}
		metrics.RecordDenied(metrics.DeniedMetricsToken)
		utils.WriteError(w, http.StatusForbidden, message)
	}
}

// ParseMetricsAllowedIPs parses METRICS_ALLOWED_IPS: comma separated IPv4
// hosts in the tunnel subnet and in the hidden_server or shared_server range.
// Invalid, out-of-zone, CIDR and duplicate entries are rejected one by one with
// one log line each; valid entries are kept. More than 16 valid entries are
// capped with one log line. It never returns an error, so the process always
// starts.
func ParseMetricsAllowedIPs(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	allowed := make([]string, 0, MaxMetricsAllowedIPs)
	seen := make(map[string]bool)
	capped := false
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if len(allowed) >= MaxMetricsAllowedIPs {
			if !capped {
				log.Printf("METRICS_ALLOWED_IPS: more than %d entries; ignoring the rest", MaxMetricsAllowedIPs)
				capped = true
			}
			break
		}
		if strings.Contains(entry, "/") {
			log.Printf("METRICS_ALLOWED_IPS: rejecting %q: CIDR is not accepted; use single IPv4 hosts", entry)
			continue
		}
		ip := net.ParseIP(entry)
		ip4 := ip.To4()
		if ip == nil || ip4 == nil {
			log.Printf("METRICS_ALLOWED_IPS: rejecting %q: not a valid IPv4 host", entry)
			continue
		}
		if ip4[0] != 10 || ip4[1] != 200 || ip4[2] != 200 {
			log.Printf("METRICS_ALLOWED_IPS: rejecting %q: not in the 10.200.200.0/24 tunnel subnet", entry)
			continue
		}
		octet := int(ip4[3])
		if octet < 16 || octet > 99 {
			log.Printf("METRICS_ALLOWED_IPS: rejecting %q: not in the hidden_server (16-49) or shared_server (50-99) range", entry)
			continue
		}
		canonical := ip4.String()
		if seen[canonical] {
			log.Printf("METRICS_ALLOWED_IPS: rejecting %q: duplicate entry", entry)
			continue
		}
		seen[canonical] = true
		allowed = append(allowed, canonical)
	}
	if len(allowed) == 0 {
		return nil
	}
	return allowed
}

func metricsSourceAllowed(remoteAddr string, allowed []net.IP) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	ip4 := ip.To4()
	if ip4 == nil || ip4[0] != 10 || ip4[1] != 200 || ip4[2] != 200 {
		return false
	}
	if ip4[3] >= 2 && ip4[3] <= 15 {
		return true
	}
	for _, candidate := range allowed {
		if candidate4 := candidate.To4(); candidate4 != nil && candidate4.Equal(ip4) {
			return true
		}
	}
	return false
}

func metricsConfiguredScraperIP(remoteAddr string, allowed []net.IP) bool {
	if len(allowed) == 0 {
		return false
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	ip4 := ip.To4()
	if ip == nil || ip4 == nil {
		return false
	}
	for _, candidate := range allowed {
		if candidate4 := candidate.To4(); candidate4 != nil && candidate4.Equal(ip4) {
			return true
		}
	}
	return false
}

func metricsBearerToken(header string) (string, bool) {
	const prefix = "Bearer "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return "", false
	}
	token := strings.TrimSpace(header[len(prefix):])
	if token == "" {
		return "", false
	}
	return token, true
}
