package middlewares

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"openward/src/metrics"
)

func TestRequireAdminIPDenialCounter(t *testing.T) {
	okHandler := func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}
	handler := RequireAdminIP(okHandler)

	before := metrics.DeniedTotal(metrics.DeniedAdminIP)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "8.8.8.8:1234"
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
	if got := metrics.DeniedTotal(metrics.DeniedAdminIP); got != before+1 {
		t.Fatalf("admin_ip count = %d, want %d", got, before+1)
	}

	allowed := httptest.NewRequest(http.MethodGet, "/", nil)
	allowed.RemoteAddr = "10.200.200.5:1234"
	rec = httptest.NewRecorder()
	handler(rec, allowed)
	if rec.Code != http.StatusOK {
		t.Fatalf("allowed status = %d, want 200", rec.Code)
	}
	if got := metrics.DeniedTotal(metrics.DeniedAdminIP); got != before+1 {
		t.Fatalf("admin_ip count changed on an allowed request: %d", got)
	}
}

func TestRequireAuthDenialCounter(t *testing.T) {
	okHandler := func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}
	handler := RequireAuth(fakeUsers{}, okHandler)
	before := metrics.DeniedTotal(metrics.DeniedUnauthorized)

	for _, tc := range []struct {
		name   string
		header string
	}{
		{name: "missing token", header: ""},
		{name: "invalid token", header: "Bearer not-a-jwt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			rec := httptest.NewRecorder()
			handler(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rec.Code)
			}
		})
	}
	if got := metrics.DeniedTotal(metrics.DeniedUnauthorized); got != before+2 {
		t.Fatalf("unauthorized count = %d, want %d", got, before+2)
	}
}

func TestRequireRoleDenialCounter(t *testing.T) {
	okHandler := func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}
	handler := RequireRole("admin", okHandler)
	before := metrics.DeniedTotal(metrics.DeniedForbidden)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}

	employee := req.WithContext(context.WithValue(req.Context(), CtxRole, "employee"))
	rec = httptest.NewRecorder()
	handler(rec, employee)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("employee status = %d, want 403", rec.Code)
	}
	if got := metrics.DeniedTotal(metrics.DeniedForbidden); got != before+2 {
		t.Fatalf("forbidden count = %d, want %d", got, before+2)
	}

	admin := req.WithContext(context.WithValue(req.Context(), CtxRole, "admin"))
	rec = httptest.NewRecorder()
	handler(rec, admin)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin status = %d, want 200", rec.Code)
	}
	if got := metrics.DeniedTotal(metrics.DeniedForbidden); got != before+2 {
		t.Fatalf("forbidden count changed on an allowed request: %d", got)
	}
}

func TestMetricsAuthDenialCounter(t *testing.T) {
	token := strings.Repeat("k", 40)
	okHandler := func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}
	handler := MetricsAuth(token, okHandler)
	adminOnly := RequireAdminIP(okHandler)

	beforeMetrics := metrics.DeniedTotal(metrics.DeniedMetricsToken)
	beforeAdmin := metrics.DeniedTotal(metrics.DeniedAdminIP)

	tests := []struct {
		name          string
		remoteAddr    string
		authorization string
		wantStatus    int
		wantCount     bool
	}{
		{name: "wrong token from loopback", remoteAddr: "127.0.0.1:1234", authorization: "Bearer wrong", wantStatus: http.StatusForbidden, wantCount: true},
		{name: "missing token from loopback", remoteAddr: "127.0.0.1:1234", wantStatus: http.StatusForbidden, wantCount: true},
		{name: "correct token from public address", remoteAddr: "8.8.8.8:1234", authorization: "Bearer " + token, wantStatus: http.StatusForbidden, wantCount: true},
		{name: "correct token from loopback", remoteAddr: "127.0.0.1:1234", authorization: "Bearer " + token, wantStatus: http.StatusOK, wantCount: false},
		{name: "admin address without token falls back", remoteAddr: "10.200.200.5:1234", wantStatus: http.StatusOK, wantCount: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tc.remoteAddr
			if tc.authorization != "" {
				req.Header.Set("Authorization", tc.authorization)
			}
			rec := httptest.NewRecorder()
			handler(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantStatus == http.StatusForbidden {
				reference := httptest.NewRecorder()
				referenceReq := httptest.NewRequest(http.MethodGet, "/", nil)
				referenceReq.RemoteAddr = tc.remoteAddr
				adminOnly(reference, referenceReq)
				if rec.Body.String() != reference.Body.String() {
					t.Fatalf("denial body changed: %q vs %q", rec.Body.String(), reference.Body.String())
				}
			}
		})
	}
	if got, want := metrics.DeniedTotal(metrics.DeniedMetricsToken), beforeMetrics+3; got != want {
		t.Fatalf("metrics_token count = %d, want %d", got, want)
	}
	if got, want := metrics.DeniedTotal(metrics.DeniedAdminIP), beforeAdmin+3; got != want {
		t.Fatalf("admin_ip count = %d, want %d (only the reference RequireAdminIP calls)", got, want)
	}
}
