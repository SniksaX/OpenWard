package main

import (
	"net/http"
	"strings"
	"testing"
)

func envMap(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestListenAddrDefault(t *testing.T) {
	got, err := listenAddrFromEnv(envMap(nil))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != ":4444" {
		t.Fatalf("default listen addr = %q, want :4444", got)
	}
}

func TestListenAddrValid(t *testing.T) {
	for _, addr := range []string{
		":4444",
		"10.200.200.1:4444",
		"127.0.0.1:8080",
		"[::1]:4444",
		"localhost:65535",
		"0.0.0.0:1",
	} {
		t.Run(addr, func(t *testing.T) {
			got, err := listenAddrFromEnv(envMap(map[string]string{"OPENWARD_LISTEN_ADDR": addr}))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != addr {
				t.Fatalf("got %q, want %q", got, addr)
			}
		})
	}
}

func TestListenAddrInvalid(t *testing.T) {
	for _, addr := range []string{
		"4444",
		"10.200.200.1",
		"10.200.200.1:",
		":http",
		":0",
		":65536",
		":-1",
		"::1:4444",
		"host:port:4444",
	} {
		t.Run(addr, func(t *testing.T) {
			_, err := listenAddrFromEnv(envMap(map[string]string{"OPENWARD_LISTEN_ADDR": addr}))
			if err == nil {
				t.Fatalf("expected an error for %q", addr)
			}
			if !strings.Contains(err.Error(), "OPENWARD_LISTEN_ADDR") {
				t.Fatalf("error %q does not name the variable", err)
			}
		})
	}
}

func TestNewHTTPServerUsesAddr(t *testing.T) {
	srv := newHTTPServer("10.200.200.1:4444", http.NotFoundHandler())
	if srv.Addr != "10.200.200.1:4444" {
		t.Fatalf("Addr = %q", srv.Addr)
	}
	srv = newHTTPServer(defaultListenAddr, http.NotFoundHandler())
	if srv.Addr != ":4444" {
		t.Fatalf("default Addr = %q", srv.Addr)
	}
}
