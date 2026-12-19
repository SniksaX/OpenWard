package routers

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"openward/src/middlewares"
)

var wantSecurityHeaders = map[string]string{
	"X-Content-Type-Options":     "nosniff",
	"X-Frame-Options":            "DENY",
	"Referrer-Policy":            "no-referrer",
	"Permissions-Policy":         "camera=(), microphone=(), geolocation=()",
	"Cross-Origin-Opener-Policy": "same-origin",
	"Content-Security-Policy":    middlewares.ContentSecurityPolicy,
}

func assertSecurityHeaders(t *testing.T, label string, rec *httptest.ResponseRecorder) {
	t.Helper()
	for name, want := range wantSecurityHeaders {
		if got := rec.Header().Values(name); len(got) != 1 || got[0] != want {
			t.Fatalf("%s: %s = %q, want exactly %q", label, name, got, want)
		}
	}
	if got := rec.Header().Get("Strict-Transport-Security"); got != "" {
		t.Fatalf("%s: HSTS must not be sent over plain HTTP, got %q", label, got)
	}
}

func TestSecurityHeadersOnEveryResponse(t *testing.T) {
	env := newAuthRouterEnv(t)
	dist := t.TempDir()
	if err := os.WriteFile(filepath.Join(dist, "index.html"), []byte("<!doctype html><title>OpenWard</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SERVE_DIR", dist)
	handler := env.router.Handler()

	serve := func(method, path, remote, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.RemoteAddr = remote
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	health := serve(http.MethodGet, "/api/healthCheck", authRouterAdminAddr, "")
	if health.Code != http.StatusOK {
		t.Fatalf("healthCheck status = %d", health.Code)
	}
	assertSecurityHeaders(t, "healthCheck", health)

	index := serve(http.MethodGet, "/", authRouterAdminAddr, "")
	if index.Code != http.StatusOK || !strings.Contains(index.Body.String(), "OpenWard") {
		t.Fatalf("static index status = %d body = %q", index.Code, index.Body.String())
	}
	assertSecurityHeaders(t, "static index", index)

	fallback := serve(http.MethodGet, "/dashboard/unknown", authRouterAdminAddr, "")
	if fallback.Code != http.StatusOK {
		t.Fatalf("SPA fallback status = %d", fallback.Code)
	}
	assertSecurityHeaders(t, "SPA fallback", fallback)

	missing := serve(http.MethodGet, "/missing.js", authRouterAdminAddr, "")
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing asset status = %d", missing.Code)
	}
	assertSecurityHeaders(t, "static 404", missing)

	unauthorized := serve(http.MethodGet, "/api/peers", authRouterAdminAddr, "")
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /api/peers status = %d, want 401", unauthorized.Code)
	}
	assertSecurityHeaders(t, "401", unauthorized)

	forbidden := serve(http.MethodGet, "/api/users", "10.200.200.100:1234", "")
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("non-admin zone status = %d, want 403", forbidden.Code)
	}
	assertSecurityHeaders(t, "403", forbidden)

	streamDenied := serve(http.MethodGet, "/api/streamStats?token=bad", authRouterAdminAddr, "")
	if streamDenied.Code != http.StatusUnauthorized {
		t.Fatalf("streamStats bad token status = %d, want 401", streamDenied.Code)
	}
	assertSecurityHeaders(t, "streamStats 401", streamDenied)
}

func TestSecurityHeadersOnCORSPreflight(t *testing.T) {
	env := newAuthRouterEnv(t)
	t.Setenv("CORS_ORIGIN", "http://localhost:3000")
	req := httptest.NewRequest(http.MethodOptions, "/api/login", nil)
	req.Header.Set("Origin", "http://localhost:3000")
	req.Header.Set("Access-Control-Request-Method", "POST")
	rec := httptest.NewRecorder()
	env.router.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("preflight status = %d, want 204", rec.Code)
	}
	assertSecurityHeaders(t, "preflight", rec)
}
