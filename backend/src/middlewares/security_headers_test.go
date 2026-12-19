package middlewares

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSecurityHeadersKeepFlusherAndHandlerHeaders(t *testing.T) {
	flushed := false
	h := SecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Fatal("SecurityHeaders hid http.Flusher from the handler")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()
		flushed = true
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/streamStats", nil))
	if !flushed || !rec.Flushed {
		t.Fatal("response was not flushed")
	}
	if rec.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("handler header lost: %q", rec.Header().Get("Content-Type"))
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Content-Security-Policy") != ContentSecurityPolicy {
		t.Fatalf("security headers missing on SSE response: %v", rec.Header())
	}
}

func TestContentSecurityPolicyAllowsSameOriginConnect(t *testing.T) {
	for _, directive := range []string{
		"default-src 'self'",
		"connect-src 'self'",
		"frame-ancestors 'none'",
		"script-src 'self' 'unsafe-inline'",
	} {
		if !strings.Contains(ContentSecurityPolicy, directive) {
			t.Fatalf("CSP %q is missing %q", ContentSecurityPolicy, directive)
		}
	}
}
