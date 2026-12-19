package middlewares

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"openward/src/db"
	"openward/src/types"
	"openward/src/utils"
)

const authTestSecret = "auth-test-secret-auth-test-secret-0123"

// fakeUsers is an in-memory AuthUserStore for tests that never reach a real
// database.
type fakeUsers map[int]types.AuthUser

func (f fakeUsers) GetAuthUserByID(id int) (types.AuthUser, bool, error) {
	user, ok := f[id]
	return user, ok, nil
}

type failingUsers struct{}

func (failingUsers) GetAuthUserByID(int) (types.AuthUser, bool, error) {
	return types.AuthUser{}, false, errors.New("database is locked")
}

func initAuthSecret(t *testing.T) {
	t.Helper()
	t.Setenv("APP_SECRET", authTestSecret)
	if err := utils.InitSecret(); err != nil {
		t.Fatal(err)
	}
}

func newAuthDB(t *testing.T) *db.AppDB {
	t.Helper()
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "auth.db"))
	app, err := db.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = app.SQL.Close() })
	if err := app.Users.CreateTable(); err != nil {
		t.Fatalf("users CreateTable: %v", err)
	}
	return app
}

func insertAuthUser(t *testing.T, app *db.AppDB, username, role string) {
	t.Helper()
	err := app.Users.InsertUser(types.UserCred{
		Username: username,
		Email:    username + "@ow.test",
		Password: "x",
		Role:     role,
	})
	if err != nil {
		t.Fatalf("insert %s: %v", username, err)
	}
}

func signRaw(t *testing.T, claims jwt.Claims) string {
	t.Helper()
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(authTestSecret))
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

type authResult struct {
	code     int
	userID   any
	username any
	role     any
}

func callAuth(t *testing.T, users AuthUserStore, token string) authResult {
	t.Helper()
	var res authResult
	h := RequireAuth(users, func(w http.ResponseWriter, r *http.Request) {
		res.userID = r.Context().Value(CtxUserID)
		res.username = r.Context().Value(CtxUsername)
		res.role = r.Context().Value(CtxRole)
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/api/peers", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	res.code = rec.Code
	if rec.Code == http.StatusUnauthorized && !strings.Contains(rec.Body.String(), "Invalid or expired token") && !strings.Contains(rec.Body.String(), "Authentication required") {
		t.Fatalf("unexpected 401 body: %s", rec.Body.String())
	}
	return res
}

func TestRequireAuthValidTokenUsesDatabaseIdentity(t *testing.T) {
	initAuthSecret(t)
	app := newAuthDB(t)
	insertAuthUser(t, app, "alice", "admin")

	token, err := utils.GenerateToken(1, "claimed-name", "claimed-role", 0)
	if err != nil {
		t.Fatal(err)
	}
	res := callAuth(t, app.Users, token)
	if res.code != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.code)
	}
	if res.userID != 1 {
		t.Fatalf("user id in context = %#v, want int 1", res.userID)
	}
	if res.username != "alice" || res.role != "admin" {
		t.Fatalf("context identity = %v/%v, want alice/admin from the database", res.username, res.role)
	}
}

func TestRequireAuthRejectsExpiredToken(t *testing.T) {
	initAuthSecret(t)
	app := newAuthDB(t)
	insertAuthUser(t, app, "alice", "admin")

	tv := int64(0)
	token := signRaw(t, utils.Claims{
		UserID:       1,
		Username:     "alice",
		Role:         "admin",
		TokenVersion: &tv,
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt:  jwt.NewNumericDate(time.Now().Add(-2 * time.Hour)),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Hour)),
		},
	})
	if res := callAuth(t, app.Users, token); res.code != http.StatusUnauthorized {
		t.Fatalf("expired token status = %d, want 401", res.code)
	}
}

func TestRequireAuthRejectsTokenWithoutExpiry(t *testing.T) {
	initAuthSecret(t)
	app := newAuthDB(t)
	insertAuthUser(t, app, "alice", "admin")

	tv := int64(0)
	token := signRaw(t, utils.Claims{UserID: 1, TokenVersion: &tv})
	if res := callAuth(t, app.Users, token); res.code != http.StatusUnauthorized {
		t.Fatalf("token without exp status = %d, want 401", res.code)
	}
}

func TestRequireAuthRejectsWrongTokenVersion(t *testing.T) {
	initAuthSecret(t)
	app := newAuthDB(t)
	insertAuthUser(t, app, "alice", "admin")

	token, err := utils.GenerateToken(1, "alice", "admin", 3)
	if err != nil {
		t.Fatal(err)
	}
	if res := callAuth(t, app.Users, token); res.code != http.StatusUnauthorized {
		t.Fatalf("wrong tv status = %d, want 401", res.code)
	}
}

func TestRequireAuthRejectsDeletedUser(t *testing.T) {
	initAuthSecret(t)
	app := newAuthDB(t)
	insertAuthUser(t, app, "alice", "admin")

	token, err := utils.GenerateToken(1, "alice", "admin", 0)
	if err != nil {
		t.Fatal(err)
	}
	if res := callAuth(t, app.Users, token); res.code != http.StatusOK {
		t.Fatalf("before delete status = %d, want 200", res.code)
	}
	if _, err := app.SQL.Exec(`DELETE FROM users WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if res := callAuth(t, app.Users, token); res.code != http.StatusUnauthorized {
		t.Fatalf("deleted user status = %d, want 401", res.code)
	}
}

func TestRequireAuthDemotedUserRoleFromDatabase(t *testing.T) {
	initAuthSecret(t)
	app := newAuthDB(t)
	insertAuthUser(t, app, "alice", "admin")

	token, err := utils.GenerateToken(1, "alice", "admin", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.SQL.Exec(`UPDATE users SET role = 'standard' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	res := callAuth(t, app.Users, token)
	if res.code != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.code)
	}
	if res.role != "standard" {
		t.Fatalf("role in context = %v, want standard from the database", res.role)
	}

	h := RequireAuth(app.Users, RequireRole("admin", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/users", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("demoted admin on admin route status = %d, want 403", rec.Code)
	}
}

func TestRequireAuthRejectsLegacyTokenWithoutVersion(t *testing.T) {
	initAuthSecret(t)
	app := newAuthDB(t)
	insertAuthUser(t, app, "alice", "admin")

	// The pre-0.8.0 payload: no tv claim.
	token := signRaw(t, jwt.MapClaims{
		"user_id":  1,
		"username": "alice",
		"role":     "admin",
		"exp":      time.Now().Add(time.Hour).Unix(),
	})
	if res := callAuth(t, app.Users, token); res.code != http.StatusUnauthorized {
		t.Fatalf("legacy token status = %d, want 401", res.code)
	}
}

func TestRequireAuthBumpedVersionInvalidatesIssuedToken(t *testing.T) {
	initAuthSecret(t)
	app := newAuthDB(t)
	insertAuthUser(t, app, "alice", "admin")

	token, err := utils.GenerateToken(1, "alice", "admin", 0)
	if err != nil {
		t.Fatal(err)
	}
	found, err := app.Users.BumpTokenVersion(1)
	if err != nil || !found {
		t.Fatalf("BumpTokenVersion found=%v err=%v", found, err)
	}
	if res := callAuth(t, app.Users, token); res.code != http.StatusUnauthorized {
		t.Fatalf("token after bump status = %d, want 401", res.code)
	}
	fresh, err := utils.GenerateToken(1, "alice", "admin", 1)
	if err != nil {
		t.Fatal(err)
	}
	if res := callAuth(t, app.Users, fresh); res.code != http.StatusOK {
		t.Fatalf("token with new tv status = %d, want 200", res.code)
	}
}

func TestRequireAuthLookupErrorIs500(t *testing.T) {
	initAuthSecret(t)
	token, err := utils.GenerateToken(1, "alice", "admin", 0)
	if err != nil {
		t.Fatal(err)
	}
	if res := callAuth(t, failingUsers{}, token); res.code != http.StatusInternalServerError {
		t.Fatalf("lookup error status = %d, want 500", res.code)
	}
}

func TestBearerToken(t *testing.T) {
	for _, tc := range []struct {
		header string
		want   string
	}{
		{header: "Bearer abc", want: "abc"},
		{header: "bearer abc", want: "abc"},
		{header: "BEARER abc", want: "abc"},
		{header: "Bearer  abc", want: "abc"},
		{header: "Bearer\tabc", want: "abc"},
		{header: "  Bearer abc  ", want: "abc"},
		{header: "Bearer", want: ""},
		{header: "Bearer ", want: ""},
		{header: "Basic abc", want: ""},
		{header: "Bearer abc def", want: ""},
		{header: "abc", want: ""},
		{header: "", want: ""},
	} {
		if got := bearerToken(tc.header); got != tc.want {
			t.Fatalf("bearerToken(%q) = %q, want %q", tc.header, got, tc.want)
		}
	}
}

func TestRequireAuthAcceptsLowercaseBearerScheme(t *testing.T) {
	initAuthSecret(t)
	token, err := utils.GenerateToken(1, "alice", "admin", 0)
	if err != nil {
		t.Fatal(err)
	}
	users := fakeUsers{1: {ID: 1, Username: "alice", Role: "admin"}}
	for _, header := range []string{"bearer " + token, "Bearer  " + token} {
		h := RequireAuth(users, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		req := httptest.NewRequest(http.MethodGet, "/api/peers", nil)
		req.Header.Set("Authorization", header)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("header %q status = %d, want 200", header[:8], rec.Code)
		}
	}
	for _, header := range []string{"Bearer", "Basic " + token, ""} {
		h := RequireAuth(users, func(w http.ResponseWriter, r *http.Request) {
			t.Fatal("handler must not run")
		})
		req := httptest.NewRequest(http.MethodGet, "/api/peers", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("header %q status = %d, want 401", header, rec.Code)
		}
	}
}
