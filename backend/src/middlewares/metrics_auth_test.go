package middlewares

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMetricsToken(t *testing.T) {
	tests := []struct {
		name  string
		token string
		want  string
	}{
		{name: "empty", token: "", want: ""},
		{name: "short", token: strings.Repeat("a", 31), want: ""},
		{name: "minimum", token: strings.Repeat("a", 32), want: strings.Repeat("a", 32)},
		{name: "long", token: strings.Repeat("b", 64), want: strings.Repeat("b", 64)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := MetricsToken(tc.token); got != tc.want {
				t.Fatalf("MetricsToken(%q) = %q, want %q", tc.token, got, tc.want)
			}
		})
	}
}

func TestMetricsAuth(t *testing.T) {
	token := strings.Repeat("k", 40)
	okHandler := func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}

	tests := []struct {
		name          string
		remoteAddr    string
		authorization string
		forwardedFor  string
		wantStatus    int
	}{
		{name: "token with loopback", remoteAddr: "127.0.0.1:1234", authorization: "Bearer " + token, wantStatus: http.StatusOK},
		{name: "token with another loopback", remoteAddr: "127.9.9.9:1234", authorization: "Bearer " + token, wantStatus: http.StatusOK},
		{name: "token with admin ip", remoteAddr: "10.200.200.5:1234", authorization: "Bearer " + token, wantStatus: http.StatusOK},
		{name: "token with public ip", remoteAddr: "8.8.8.8:1234", authorization: "Bearer " + token, wantStatus: http.StatusForbidden},
		{name: "wrong token with loopback", remoteAddr: "127.0.0.1:1234", authorization: "Bearer wrong", wantStatus: http.StatusForbidden},
		{name: "missing token with loopback", remoteAddr: "127.0.0.1:1234", wantStatus: http.StatusForbidden},
		{name: "missing token with admin ip", remoteAddr: "10.200.200.5:1234", wantStatus: http.StatusOK},
		{name: "missing token with employee ip", remoteAddr: "10.200.200.100:1234", wantStatus: http.StatusForbidden},
		{name: "basic scheme with loopback", remoteAddr: "127.0.0.1:1234", authorization: "Basic " + token, wantStatus: http.StatusForbidden},
		{name: "forwarded header ignored for token path", remoteAddr: "10.200.200.100:1234", authorization: "Bearer " + token, forwardedFor: "10.200.200.5", wantStatus: http.StatusForbidden},
		{name: "forwarded loopback header does not help a public address", remoteAddr: "8.8.8.8:1234", authorization: "Bearer " + token, forwardedFor: "127.0.0.1", wantStatus: http.StatusForbidden},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TRUSTED_PROXY", "")
			handler := MetricsAuth(token, okHandler)
			req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
			req.RemoteAddr = tc.remoteAddr
			if tc.authorization != "" {
				req.Header.Set("Authorization", tc.authorization)
			}
			if tc.forwardedFor != "" {
				req.Header.Set("X-Forwarded-For", tc.forwardedFor)
			}
			recorder := httptest.NewRecorder()
			handler(recorder, req)
			if recorder.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", recorder.Code, tc.wantStatus)
			}
		})
	}
}
