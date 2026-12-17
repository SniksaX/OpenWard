package middlewares

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func captureMetricsLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buffer bytes.Buffer
	log.SetOutput(&buffer)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buffer
}

func TestParseMetricsAllowedIPs(t *testing.T) {
	buffer := captureMetricsLog(t)
	raw := "10.200.200.16, 10.200.200.60, 10.200.200.16, 10.200.200.5, 10.200.200.100, 10.200.200.15, 10.200.200.200, 10.200.200.16/32, 10.200.201.16, 8.8.8.8, not-an-ip, 10.200.200.300"
	got := ParseMetricsAllowedIPs(raw)
	want := []string{"10.200.200.16", "10.200.200.60"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("allowed = %v, want %v", got, want)
	}
	logs := buffer.String()
	if got := strings.Count(logs, "METRICS_ALLOWED_IPS: rejecting"); got != 10 {
		t.Fatalf("rejection log lines = %d, want 10:\n%s", got, logs)
	}
	for _, entry := range []string{"10.200.200.16/32", "10.200.201.16", "8.8.8.8", "not-an-ip", "10.200.200.300", "10.200.200.100", "10.200.200.5", "duplicate"} {
		if !strings.Contains(logs, entry) {
			t.Fatalf("log is missing rejection detail %q:\n%s", entry, logs)
		}
	}
}

func TestParseMetricsAllowedIPsBoundariesAndEmpty(t *testing.T) {
	buffer := captureMetricsLog(t)
	got := ParseMetricsAllowedIPs("10.200.200.16,10.200.200.49,10.200.200.50,10.200.200.99")
	if strings.Join(got, ",") != "10.200.200.16,10.200.200.49,10.200.200.50,10.200.200.99" {
		t.Fatalf("boundary allowed = %v", got)
	}
	if logs := buffer.String(); logs != "" {
		t.Fatalf("boundary entries logged: %s", logs)
	}
	for _, raw := range []string{"", "   ", ",", " , "} {
		out := ParseMetricsAllowedIPs(raw)
		if out != nil {
			t.Fatalf("empty %q returned %v", raw, out)
		}
	}
	if logs := buffer.String(); logs != "" {
		t.Fatalf("empty value logged: %s", logs)
	}
}

func TestParseMetricsAllowedIPsCapsAt16(t *testing.T) {
	buffer := captureMetricsLog(t)
	entries := make([]string, 0, 17)
	for octet := 16; octet <= 32; octet++ {
		entries = append(entries, "10.200.200."+itoa(octet))
	}
	got := ParseMetricsAllowedIPs(strings.Join(entries, ","))
	if len(got) != MaxMetricsAllowedIPs {
		t.Fatalf("allowed count = %d, want %d", len(got), MaxMetricsAllowedIPs)
	}
	logs := buffer.String()
	if strings.Count(logs, "more than 16 entries") != 1 {
		t.Fatalf("cap log lines = %d, want 1: %q", strings.Count(logs, "more than 16 entries"), logs)
	}
}

func itoa(value int) string {
	if value < 10 {
		return string(rune('0' + value))
	}
	return string(rune('0'+value/10)) + string(rune('0'+value%10))
}

func TestMetricsAuthWithAllowedIPs(t *testing.T) {
	token := strings.Repeat("m", 40)
	okHandler := func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }
	buffer := captureMetricsLog(t)
	rawAllowed := "10.200.200.20,10.200.200.60,10.200.200.100"
	allowed := ParseMetricsAllowedIPs(rawAllowed)
	if strings.Join(allowed, ",") != "10.200.200.20,10.200.200.60" {
		t.Fatalf("parsed allowed = %v", allowed)
	}
	if !strings.Contains(buffer.String(), "10.200.200.100") {
		t.Fatalf("listed employee IP was not rejected: %s", buffer.String())
	}

	tests := []struct {
		name          string
		remoteAddr    string
		authorization string
		forwardedFor  string
		wantStatus    int
	}{
		{name: "allowed hidden with token", remoteAddr: "10.200.200.20:1234", authorization: "Bearer " + token, wantStatus: http.StatusOK},
		{name: "allowed shared with token", remoteAddr: "10.200.200.60:1234", authorization: "Bearer " + token, wantStatus: http.StatusOK},
		{name: "allowed hidden without token", remoteAddr: "10.200.200.20:1234", wantStatus: http.StatusForbidden},
		{name: "allowed hidden with wrong token", remoteAddr: "10.200.200.20:1234", authorization: "Bearer wrong", wantStatus: http.StatusForbidden},
		{name: "unlisted hidden with token", remoteAddr: "10.200.200.21:1234", authorization: "Bearer " + token, wantStatus: http.StatusForbidden},
		{name: "listed employee is rejected at parse and denied", remoteAddr: "10.200.200.100:1234", authorization: "Bearer " + token, wantStatus: http.StatusForbidden},
		{name: "admin without token unchanged", remoteAddr: "10.200.200.5:1234", wantStatus: http.StatusOK},
		{name: "admin with token unchanged", remoteAddr: "10.200.200.5:1234", authorization: "Bearer " + token, wantStatus: http.StatusOK},
		{name: "loopback without token unchanged", remoteAddr: "127.0.0.1:1234", wantStatus: http.StatusForbidden},
		{name: "loopback with token unchanged", remoteAddr: "127.0.0.1:1234", authorization: "Bearer " + token, wantStatus: http.StatusOK},
		{name: "allowed hidden without token cannot spoof admin via forwarded header", remoteAddr: "10.200.200.20:1234", forwardedFor: "10.200.200.5", wantStatus: http.StatusForbidden},
		{name: "unlisted public with token cannot spoof allowed via forwarded header", remoteAddr: "8.8.8.8:1234", authorization: "Bearer " + token, forwardedFor: "10.200.200.20", wantStatus: http.StatusForbidden},
		{name: "allowed hidden with token ignores forwarded header", remoteAddr: "10.200.200.20:1234", authorization: "Bearer " + token, forwardedFor: "8.8.8.8", wantStatus: http.StatusOK},
		{name: "allowed hidden with basic scheme denied", remoteAddr: "10.200.200.20:1234", authorization: "Basic " + token, wantStatus: http.StatusForbidden},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TRUSTED_PROXY", "")
			handler := MetricsAuthWithAllowed(token, allowed, okHandler)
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
