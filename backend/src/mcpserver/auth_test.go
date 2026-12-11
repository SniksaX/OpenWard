package mcpserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAdminSource(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		want       bool
	}{
		{name: "admin lowest", remoteAddr: "10.200.200.2:1234", want: true},
		{name: "admin middle", remoteAddr: "10.200.200.5:1234", want: true},
		{name: "admin highest", remoteAddr: "10.200.200.15:1234", want: true},
		{name: "gateway", remoteAddr: "10.200.200.1:1234", want: false},
		{name: "hidden server", remoteAddr: "10.200.200.16:1234", want: false},
		{name: "employee", remoteAddr: "10.200.200.100:1234", want: false},
		{name: "public", remoteAddr: "8.8.8.8:1234", want: false},
		{name: "ipv6", remoteAddr: "[::1]:1234", want: false},
		{name: "no port", remoteAddr: "10.200.200.5", want: true},
		{name: "empty", remoteAddr: "", want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := adminSource(tc.remoteAddr); got != tc.want {
				t.Fatalf("adminSource(%q) = %v, want %v", tc.remoteAddr, got, tc.want)
			}
		})
	}
}

func TestAuthMatrix(t *testing.T) {
	token := strings.Repeat("k", 40)
	server, err := New(Config{Enabled: true, Token: token, Addr: "10.200.200.1:4445"}, healthyDeps(), "test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	tests := []struct {
		name          string
		remoteAddr    string
		authorization string
		wantAllowed   bool
	}{
		{name: "admin with valid token", remoteAddr: "10.200.200.5:1234", authorization: "Bearer " + token, wantAllowed: true},
		{name: "lowest admin with valid token", remoteAddr: "10.200.200.2:1", authorization: "Bearer " + token, wantAllowed: true},
		{name: "highest admin with valid token", remoteAddr: "10.200.200.15:1", authorization: "Bearer " + token, wantAllowed: true},
		{name: "missing authorization", remoteAddr: "10.200.200.5:1234", authorization: "", wantAllowed: false},
		{name: "wrong token", remoteAddr: "10.200.200.5:1234", authorization: "Bearer wrong", wantAllowed: false},
		{name: "basic scheme", remoteAddr: "10.200.200.5:1234", authorization: "Basic " + token, wantAllowed: false},
		{name: "empty bearer", remoteAddr: "10.200.200.5:1234", authorization: "Bearer ", wantAllowed: false},
		{name: "employee with valid token", remoteAddr: "10.200.200.100:1234", authorization: "Bearer " + token, wantAllowed: false},
		{name: "public with valid token", remoteAddr: "8.8.8.8:1234", authorization: "Bearer " + token, wantAllowed: false},
		{name: "empty remote address", remoteAddr: "", authorization: "Bearer " + token, wantAllowed: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := newMCPRequest(t, tc.remoteAddr, tc.authorization)
			rec := httptest.NewRecorder()
			server.Handler().ServeHTTP(rec, req)

			allowed := rec.Code != http.StatusUnauthorized && rec.Code != http.StatusForbidden
			if allowed != tc.wantAllowed {
				t.Fatalf("status = %d, allowed = %v, want %v", rec.Code, allowed, tc.wantAllowed)
			}
			if !tc.wantAllowed && strings.Contains(rec.Body.String(), token) {
				t.Fatal("auth failure response leaks the token")
			}
		})
	}
}

func TestAuthIgnoresForwardedFor(t *testing.T) {
	token := strings.Repeat("k", 40)
	server, err := New(Config{Enabled: true, Token: token, Addr: "10.200.200.1:4445"}, healthyDeps(), "test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	req := newMCPRequest(t, "10.200.200.100:1234", "Bearer "+token)
	req.Header.Set("X-Forwarded-For", "10.200.200.5")
	req.Header.Set("X-Real-IP", "10.200.200.5")
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d; forwarded headers must not grant access", rec.Code, http.StatusForbidden)
	}
}

func TestNoDevBypass(t *testing.T) {
	t.Setenv("APP_ENV", "dev")
	t.Setenv("ALLOW_INSECURE_LOCAL", "true")

	token := strings.Repeat("k", 40)
	server, err := New(Config{Enabled: true, Token: token, Addr: "10.200.200.1:4445"}, healthyDeps(), "test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	req := newMCPRequest(t, "10.200.200.100:1234", "Bearer "+token)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d; dev mode must not bypass MCP auth", rec.Code, http.StatusForbidden)
	}
}

func newMCPRequest(t *testing.T, remoteAddr, authorization string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.RemoteAddr = remoteAddr
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	return req
}
