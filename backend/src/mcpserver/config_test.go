package mcpserver

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateAddr(t *testing.T) {
	tests := []struct {
		name    string
		addr    string
		wantErr bool
	}{
		{name: "vpn gateway", addr: "10.200.200.1:4445", wantErr: false},
		{name: "vpn admin peer", addr: "10.200.200.5:4445", wantErr: false},
		{name: "loopback", addr: "127.0.0.1:4445", wantErr: false},
		{name: "loopback other", addr: "127.9.9.9:4445", wantErr: false},
		{name: "wildcard ipv4", addr: "0.0.0.0:4445", wantErr: true},
		{name: "wildcard ipv6", addr: "[::]:4445", wantErr: true},
		{name: "empty host", addr: ":4445", wantErr: true},
		{name: "no port", addr: "10.200.200.1", wantErr: true},
		{name: "port zero", addr: "10.200.200.1:0", wantErr: true},
		{name: "port too high", addr: "10.200.200.1:65536", wantErr: true},
		{name: "other private network", addr: "192.168.1.1:4445", wantErr: true},
		{name: "public address", addr: "8.8.8.8:4445", wantErr: true},
		{name: "other vpn subnet", addr: "10.200.201.1:4445", wantErr: true},
		{name: "ipv6 loopback", addr: "[::1]:4445", wantErr: true},
		{name: "hostname", addr: "localhost:4445", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateAddr(tc.addr)
			if tc.wantErr && err == nil {
				t.Fatalf("ValidateAddr(%q) = nil, want error", tc.addr)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("ValidateAddr(%q) = %v, want nil", tc.addr, err)
			}
		})
	}
}

func TestConfigFromEnv(t *testing.T) {
	longToken := strings.Repeat("t", 32)
	shortToken := strings.Repeat("s", 31)

	tests := []struct {
		name        string
		env         map[string]string
		wantEnabled bool
		wantErr     error
		wantAddr    string
	}{
		{name: "no token disables", env: map[string]string{}, wantEnabled: false, wantErr: nil},
		{name: "short token", env: map[string]string{"MCP_TOKEN": shortToken}, wantEnabled: false, wantErr: ErrShortToken},
		{name: "valid token uses default address", env: map[string]string{"MCP_TOKEN": longToken}, wantEnabled: true, wantAddr: DefaultAddr},
		{name: "valid token and address", env: map[string]string{"MCP_TOKEN": longToken, "MCP_ADDR": "127.0.0.1:4445"}, wantEnabled: true, wantAddr: "127.0.0.1:4445"},
		{name: "valid token and vpn address", env: map[string]string{"MCP_TOKEN": longToken, "MCP_ADDR": "10.200.200.5:4445"}, wantEnabled: true, wantAddr: "10.200.200.5:4445"},
		{name: "invalid address disables", env: map[string]string{"MCP_TOKEN": longToken, "MCP_ADDR": "0.0.0.0:4445"}, wantEnabled: false, wantErr: errNonNil{}},
		{name: "public address disables", env: map[string]string{"MCP_TOKEN": longToken, "MCP_ADDR": "8.8.8.8:4445"}, wantEnabled: false, wantErr: errNonNil{}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			getenv := func(key string) string { return tc.env[key] }
			cfg, err := ConfigFromEnv(getenv)
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("ConfigFromEnv() error = %v, want nil", err)
				}
			} else if err == nil {
				t.Fatalf("ConfigFromEnv() error = nil, want error")
			}
			if cfg.Enabled != tc.wantEnabled {
				t.Fatalf("Enabled = %v, want %v", cfg.Enabled, tc.wantEnabled)
			}
			if tc.wantAddr != "" && cfg.Addr != tc.wantAddr {
				t.Fatalf("Addr = %q, want %q", cfg.Addr, tc.wantAddr)
			}
			if cfg.Token != "" && err != nil && strings.Contains(err.Error(), cfg.Token) {
				t.Fatal("configuration error leaks the token")
			}
		})
	}
}

func TestShortTokenDoesNotLeakToken(t *testing.T) {
	token := strings.Repeat("s", 31)
	_, err := ConfigFromEnv(func(string) string { return token })
	if !errors.Is(err, ErrShortToken) {
		t.Fatalf("error = %v, want ErrShortToken", err)
	}
	if strings.Contains(err.Error(), token) {
		t.Fatal("short token error leaks the token")
	}
}

// errNonNil is a sentinel used by table cases that only require any error.
type errNonNil struct{}

func (errNonNil) Error() string { return "expected error" }
