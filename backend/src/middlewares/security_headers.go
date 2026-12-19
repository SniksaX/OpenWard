package middlewares

import "net/http"

// ContentSecurityPolicy is sent on every response. 'unsafe-inline' in
// script-src is required by the Next.js static export, which embeds its React
// Server Components payload as inline <script> tags whose content changes on
// every build. 'unsafe-inline' in style-src covers React style attributes and
// the <style> element the chart component injects. The SSE stream and every
// API call are same-origin, so connect-src 'self' is enough.
const ContentSecurityPolicy = "default-src 'self'; " +
	"script-src 'self' 'unsafe-inline'; " +
	"style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data:; " +
	"font-src 'self' data:; " +
	"connect-src 'self'; " +
	"frame-ancestors 'none'; " +
	"base-uri 'self'; " +
	"form-action 'self'"

// securityHeaders is applied to every response, API and static frontend alike.
// HSTS is deliberately absent: the dashboard is plain HTTP inside WireGuard.
var securityHeaders = []struct {
	name  string
	value string
}{
	{"X-Content-Type-Options", "nosniff"},
	{"X-Frame-Options", "DENY"},
	{"Referrer-Policy", "no-referrer"},
	{"Permissions-Policy", "camera=(), microphone=(), geolocation=()"},
	{"Cross-Origin-Opener-Policy", "same-origin"},
	{"Content-Security-Policy", ContentSecurityPolicy},
}

// SecurityHeaders sets the security headers before the wrapped handler runs.
// It passes the original ResponseWriter through, so http.Flusher keeps working
// for the SSE stream.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		for _, h := range securityHeaders {
			header.Set(h.name, h.value)
		}
		next.ServeHTTP(w, r)
	})
}
