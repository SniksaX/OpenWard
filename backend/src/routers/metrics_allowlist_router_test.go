package routers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMetricsAllowedIPsRouter(t *testing.T) {
	token := strings.Repeat("a", 40)
	t.Setenv("METRICS_TOKEN", token)
	t.Setenv("METRICS_ALLOWED_IPS", "10.200.200.20,10.200.200.100")
	router := newTokenRouter(t)

	tests := []struct {
		name          string
		path          string
		remoteAddr    string
		authorization string
		forwardedFor  string
		wantStatus    int
	}{
		{name: "allowed scraper with token gets metrics", path: "/metrics", remoteAddr: "10.200.200.20:1234", authorization: "Bearer " + token, wantStatus: http.StatusOK},
		{name: "allowed scraper without token denied", path: "/metrics", remoteAddr: "10.200.200.20:1234", wantStatus: http.StatusForbidden},
		{name: "allowed scraper with wrong token denied", path: "/metrics", remoteAddr: "10.200.200.20:1234", authorization: "Bearer wrong", wantStatus: http.StatusForbidden},
		{name: "unlisted hidden scraper denied", path: "/metrics", remoteAddr: "10.200.200.21:1234", authorization: "Bearer " + token, wantStatus: http.StatusForbidden},
		{name: "listed employee rejected and denied", path: "/metrics", remoteAddr: "10.200.200.100:1234", authorization: "Bearer " + token, wantStatus: http.StatusForbidden},
		{name: "allowed scraper with token cannot reach peers API", path: "/api/peers", remoteAddr: "10.200.200.20:1234", authorization: "Bearer " + token, wantStatus: http.StatusForbidden},
		{name: "allowed scraper cannot spoof admin forwarded header", path: "/api/peers", remoteAddr: "10.200.200.20:1234", authorization: "Bearer " + token, forwardedFor: "10.200.200.5", wantStatus: http.StatusForbidden},
		{name: "admin still reaches peers API ip gate", path: "/api/peers", remoteAddr: "10.200.200.5:1234", wantStatus: http.StatusUnauthorized},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.RemoteAddr = tc.remoteAddr
			if tc.authorization != "" {
				req.Header.Set("Authorization", tc.authorization)
			}
			if tc.forwardedFor != "" {
				req.Header.Set("X-Forwarded-For", tc.forwardedFor)
			}
			recorder := httptest.NewRecorder()
			router.RouterMux.ServeHTTP(recorder, req)
			if recorder.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", recorder.Code, tc.wantStatus, recorder.Body.String())
			}
		})
	}
}
