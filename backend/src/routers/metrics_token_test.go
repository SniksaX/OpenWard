package routers

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"openward/src/db"
)

func newTokenRouter(t *testing.T) *TypeRouter {
	t.Helper()
	t.Setenv("APP_ENV", "dev")
	t.Setenv("DB_PATH", t.TempDir()+"/metrics-token.db")

	app, err := db.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = app.SQL.Close() })
	if err := app.Users.CreateTable(); err != nil {
		t.Fatalf("users CreateTable: %v", err)
	}
	if err := app.Peers.CreateTable(); err != nil {
		t.Fatalf("peers CreateTable: %v", err)
	}

	router := CreateRouter(app)
	router.RegisterRouter()
	return router
}

func TestMetricsTokenRouting(t *testing.T) {
	longToken := strings.Repeat("t", 40)
	shortToken := strings.Repeat("s", 31)

	tests := []struct {
		name          string
		envToken      string
		remoteAddr    string
		authorization string
		forwardedFor  string
		wantStatus    int
	}{
		{name: "token with loopback", envToken: longToken, remoteAddr: "127.0.0.1:1234", authorization: "Bearer " + longToken, wantStatus: http.StatusOK},
		{name: "token with admin ip", envToken: longToken, remoteAddr: "10.200.200.5:1234", authorization: "Bearer " + longToken, wantStatus: http.StatusOK},
		{name: "token with public ip", envToken: longToken, remoteAddr: "8.8.8.8:1234", authorization: "Bearer " + longToken, wantStatus: http.StatusForbidden},
		{name: "wrong token with loopback", envToken: longToken, remoteAddr: "127.0.0.1:1234", authorization: "Bearer wrong", wantStatus: http.StatusForbidden},
		{name: "no token with loopback", envToken: longToken, remoteAddr: "127.0.0.1:1234", wantStatus: http.StatusForbidden},
		{name: "no token with admin ip stays allowed", envToken: longToken, remoteAddr: "10.200.200.5:1234", wantStatus: http.StatusOK},
		{name: "forwarded header ignored", envToken: longToken, remoteAddr: "8.8.8.8:1234", authorization: "Bearer " + longToken, forwardedFor: "127.0.0.1", wantStatus: http.StatusForbidden},
		{name: "token unset admin ip unchanged", envToken: "", remoteAddr: "10.200.200.5:1234", wantStatus: http.StatusOK},
		{name: "token unset loopback unchanged", envToken: "", remoteAddr: "127.0.0.1:1234", wantStatus: http.StatusForbidden},
		{name: "short token ignored admin ip", envToken: shortToken, remoteAddr: "10.200.200.5:1234", wantStatus: http.StatusOK},
		{name: "short token ignored loopback", envToken: shortToken, remoteAddr: "127.0.0.1:1234", wantStatus: http.StatusForbidden},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("METRICS_TOKEN", tc.envToken)
			router := newTokenRouter(t)
			req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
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

func TestMetricsTokenShortLogsOnce(t *testing.T) {
	t.Setenv("METRICS_TOKEN", strings.Repeat("s", 31))
	var buffer bytes.Buffer
	log.SetOutput(&buffer)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	_ = newTokenRouter(t)

	message := buffer.String()
	if count := strings.Count(message, "METRICS_TOKEN"); count != 1 {
		t.Fatalf("METRICS_TOKEN log lines = %d, want 1: %q", count, message)
	}
}
