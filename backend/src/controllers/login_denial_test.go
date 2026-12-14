package controllers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"openward/src/metrics"
)

func TestLoginFailureCounter(t *testing.T) {
	ctrl, _, _ := newTestUsersController(t)

	before := metrics.LoginFailureTotal()
	req := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"email":"nobody@example.invalid","password":"wrong"}`))
	rec := httptest.NewRecorder()
	ctrl.Login(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401; body=%s", rec.Code, rec.Body.String())
	}
	if got := metrics.LoginFailureTotal(); got != before+1 {
		t.Fatalf("login failures = %d, want %d", got, before+1)
	}

	malformed := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"email":`))
	rec = httptest.NewRecorder()
	ctrl.Login(rec, malformed)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed status = %d, want 400", rec.Code)
	}
	if got := metrics.LoginFailureTotal(); got != before+1 {
		t.Fatalf("malformed JSON changed login failures: %d", got)
	}
}
