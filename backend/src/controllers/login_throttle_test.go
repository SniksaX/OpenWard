package controllers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"openward/src/types"
	"openward/src/utils"
)

func newLoginTestController(t *testing.T) *UsersController {
	t.Helper()
	t.Setenv("APP_SECRET", strings.Repeat("c", 40))
	t.Setenv("TRUSTED_PROXY", "")
	if err := utils.InitSecret(); err != nil {
		t.Fatal(err)
	}
	ctrl, app, _ := newTestUsersController(t)
	hash, err := bcrypt.GenerateFromPassword([]byte("right password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Users.InsertUser(types.UserCred{Username: "alice", Email: "alice@ow.test", Password: string(hash), Role: "admin"}); err != nil {
		t.Fatal(err)
	}
	return ctrl
}

func postLogin(ctrl *UsersController, remote, email, password string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"email": email, "password": password})
	req := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(string(body)))
	req.RemoteAddr = remote
	rec := httptest.NewRecorder()
	ctrl.Login(rec, req)
	return rec
}

func errorMessage(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %s", rec.Body.String())
	}
	return body["error"]
}

func TestLoginFailuresShareOneMessage(t *testing.T) {
	ctrl := newLoginTestController(t)
	for _, tc := range []struct {
		name, remote, email, password string
	}{
		{"unknown email", "10.200.200.2:1", "nobody@ow.test", "x"},
		{"wrong password", "10.200.200.3:1", "alice@ow.test", "x"},
		{"empty password", "10.200.200.4:1", "alice@ow.test", ""},
		{"empty email", "10.200.200.5:1", "", "x"},
	} {
		rec := postLogin(ctrl, tc.remote, tc.email, tc.password)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s status = %d, want 401", tc.name, rec.Code)
		}
		if got := errorMessage(t, rec); got != "invalid email or password" {
			t.Fatalf("%s message = %q", tc.name, got)
		}
	}
}

func TestLoginThrottleReturns429WithRetryAfter(t *testing.T) {
	ctrl := newLoginTestController(t)
	for i := 0; i < 5; i++ {
		if rec := postLogin(ctrl, "10.200.200.5:1234", "alice@ow.test", "wrong"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i+1, rec.Code)
		}
	}
	rec := postLogin(ctrl, "10.200.200.5:1234", "alice@ow.test", "right password")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("sixth attempt status = %d, want 429", rec.Code)
	}
	retry, err := strconv.Atoi(rec.Header().Get("Retry-After"))
	if err != nil || retry < 1 || retry > 900 {
		t.Fatalf("Retry-After = %q, want 1 to 900 seconds", rec.Header().Get("Retry-After"))
	}
	if got := errorMessage(t, rec); got != "too many login attempts, try again later" {
		t.Fatalf("429 message = %q", got)
	}
	if strings.Contains(rec.Body.String(), "token") {
		t.Fatalf("429 body leaked a token: %s", rec.Body.String())
	}

	// The email key blocks the same account from another admin IP.
	if rec := postLogin(ctrl, "10.200.200.6:1234", "ALICE@ow.test", "right password"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("other IP, same email status = %d, want 429", rec.Code)
	}
	// The IP key blocks other accounts from the same IP.
	if rec := postLogin(ctrl, "10.200.200.5:9999", "bob@ow.test", "x"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("same IP, other email status = %d, want 429", rec.Code)
	}
}

func TestLoginSuccessClearsEmailKey(t *testing.T) {
	ctrl := newLoginTestController(t)
	for i := 0; i < 4; i++ {
		postLogin(ctrl, "10.200.200.5:1234", "alice@ow.test", "wrong")
	}
	if rec := postLogin(ctrl, "10.200.200.6:1234", "alice@ow.test", "right password"); rec.Code != http.StatusOK {
		t.Fatalf("success status = %d: %s", rec.Code, rec.Body.String())
	}
	// Four more failures from a third IP would block if the email key had kept
	// the earlier four.
	for i := 0; i < 4; i++ {
		postLogin(ctrl, "10.200.200.7:1234", "alice@ow.test", "wrong")
	}
	if rec := postLogin(ctrl, "10.200.200.8:1234", "alice@ow.test", "right password"); rec.Code != http.StatusOK {
		t.Fatalf("email key was not cleared by success: status %d", rec.Code)
	}
}

func TestLoginDatabaseErrorIs500Generic(t *testing.T) {
	ctrl := newLoginTestController(t)
	if err := ctrl.DB.Close(); err != nil {
		t.Fatal(err)
	}
	rec := postLogin(ctrl, "10.200.200.5:1234", "alice@ow.test", "right password")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if got := errorMessage(t, rec); got != "internal server error" {
		t.Fatalf("500 message = %q", got)
	}
}
