package middlewares

import (
	"crypto/sha256"
	"crypto/subtle"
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

// MetricsAuth allows a request when it carries the bearer token from a loopback
// or admin-zone RemoteAddr, and falls back to RequireAdminIP unchanged. Source
// addresses are read from RemoteAddr only; forwarded headers are not consulted
// on the token path.
func MetricsAuth(token string, next http.HandlerFunc) http.HandlerFunc {
	tokenHash := sha256.Sum256([]byte(token))

	return func(w http.ResponseWriter, r *http.Request) {
		if metricsSourceAllowed(r.RemoteAddr) {
			if candidate, ok := metricsBearerToken(r.Header.Get("Authorization")); ok {
				candidateHash := sha256.Sum256([]byte(candidate))
				if subtle.ConstantTimeCompare(candidateHash[:], tokenHash[:]) == 1 {
					next.ServeHTTP(w, r)
					return
				}
			}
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

func metricsSourceAllowed(remoteAddr string) bool {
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
	return ip4[3] >= 2 && ip4[3] <= 15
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
