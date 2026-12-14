package middlewares

import (
	"log"
	"net"
	"net/http"
	"os"

	"openward/src/metrics"
	"openward/src/utils"
)

func insecureLocalBypass() bool {
	return os.Getenv("APP_ENV") == "dev" && os.Getenv("ALLOW_INSECURE_LOCAL") == "true"
}

func WarnIfInsecureLocal() {
	if !insecureLocalBypass() {
		return
	}
	log.Println("************************************************************************")
	log.Println("WARNING: RequireAdminIP is BYPASSED")
	log.Println("APP_ENV=dev and ALLOW_INSECURE_LOCAL=true — admin IP enforcement is disabled")
	log.Println("Do not use this configuration in production")
	log.Println("************************************************************************")
}

// adminIPDenial reports whether the admin-IP middleware would deny the
// request and, if so, the exact error message it returns.
func adminIPDenial(r *http.Request) (string, bool) {
	if insecureLocalBypass() {
		return "", false
	}

	ipStr := utils.ClientIP(r)
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return "Invalid connection format", true
	}
	ip4 := ip.To4()
	if ip4 == nil {
		return "IPv6 connections are not supported", true
	}

	if ip4[0] == 10 && ip4[1] == 200 && ip4[2] == 200 {
		lastOctet := ip4[3]
		if lastOctet >= 2 && lastOctet <= 15 {
			return "", false
		}
	}

	return "Network Error: Unauthorized device IP. Only VPN Admins can access this system.", true
}

func RequireAdminIP(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		message, denied := adminIPDenial(r)
		if !denied {
			next.ServeHTTP(w, r)
			return
		}
		metrics.RecordDenied(metrics.DeniedAdminIP)
		utils.WriteError(w, http.StatusForbidden, message)
	}
}
