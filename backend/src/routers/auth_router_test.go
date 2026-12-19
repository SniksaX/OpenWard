package routers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"openward/src/db"
	"openward/src/types"
	"openward/src/utils"
)

const authRouterAdminAddr = "10.200.200.5:1234"

type authRouterEnv struct {
	router *TypeRouter
	app    *db.AppDB
}

func newAuthRouterEnv(t *testing.T) *authRouterEnv {
	t.Helper()
	t.Setenv("APP_ENV", "dev")
	t.Setenv("ALLOW_INSECURE_LOCAL", "")
	t.Setenv("TRUSTED_PROXY", "")
	t.Setenv("METRICS_TOKEN", "")
	t.Setenv("METRICS_ALLOWED_IPS", "")
	t.Setenv("DB_PATH", t.TempDir()+"/auth-router.db")
	t.Setenv("APP_SECRET", strings.Repeat("s", 40))
	if err := utils.InitSecret(); err != nil {
		t.Fatalf("InitSecret: %v", err)
	}
	app, err := db.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = app.SQL.Close() })
	for name, create := range map[string]func() error{
		"users":       app.Users.CreateTable,
		"peers":       app.Peers.CreateTable,
		"endpoint IP": app.EndpointIPs.CreateTable,
		"settings":    app.Settings.CreateTable,
	} {
		if err := create(); err != nil {
			t.Fatalf("%s CreateTable: %v", name, err)
		}
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("correct horse battery"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Users.InsertUser(types.UserCred{Username: "alice", Email: "alice@ow.test", Password: string(hash), Role: "admin"}); err != nil {
		t.Fatalf("insert alice: %v", err)
	}
	router := CreateRouter(app)
	router.RegisterRouter()
	return &authRouterEnv{router: router, app: app}
}

func (e *authRouterEnv) do(t *testing.T, method, path, remote, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = remote
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	e.router.RouterMux.ServeHTTP(rec, req)
	return rec
}

func (e *authRouterEnv) login(t *testing.T) string {
	t.Helper()
	rec := e.do(t, http.MethodPost, "/api/login", authRouterAdminAddr, "", `{"email":"alice@ow.test","password":"correct horse battery"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("login status = %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Token == "" {
		t.Fatalf("login body %s err=%v", rec.Body.String(), err)
	}
	return body.Token
}

func TestLogoutInvalidatesIssuedToken(t *testing.T) {
	env := newAuthRouterEnv(t)
	token := env.login(t)
	other := env.login(t)

	if rec := env.do(t, http.MethodGet, "/api/users", authRouterAdminAddr, token, ""); rec.Code != http.StatusOK {
		t.Fatalf("GET /api/users before logout = %d: %s", rec.Code, rec.Body.String())
	}
	rec := env.do(t, http.MethodPost, "/api/logout", authRouterAdminAddr, token, "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("logout status = %d, want 204: %s", rec.Code, rec.Body.String())
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("logout body = %q, want empty", rec.Body.String())
	}
	for name, tok := range map[string]string{"logged out token": token, "other session token": other} {
		if rec := env.do(t, http.MethodGet, "/api/users", authRouterAdminAddr, tok, ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s after logout = %d, want 401", name, rec.Code)
		}
	}
	if rec := env.do(t, http.MethodPost, "/api/logout", authRouterAdminAddr, token, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("second logout with revoked token = %d, want 401", rec.Code)
	}

	fresh := env.login(t)
	if rec := env.do(t, http.MethodGet, "/api/users", authRouterAdminAddr, fresh, ""); rec.Code != http.StatusOK {
		t.Fatalf("fresh login after logout = %d, want 200", rec.Code)
	}
}

func TestLogoutRequiresToken(t *testing.T) {
	env := newAuthRouterEnv(t)
	if rec := env.do(t, http.MethodPost, "/api/logout", authRouterAdminAddr, "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("logout without token = %d, want 401", rec.Code)
	}
	user, _, err := env.app.Users.GetAuthUserByID(1)
	if err != nil {
		t.Fatal(err)
	}
	if user.TokenVersion != 0 {
		t.Fatalf("unauthenticated logout changed tv to %d", user.TokenVersion)
	}
}

func TestLogoutAllowedOutsideAdminZone(t *testing.T) {
	env := newAuthRouterEnv(t)
	token, err := utils.GenerateToken(1, "alice", "admin", 0)
	if err != nil {
		t.Fatal(err)
	}
	if rec := env.do(t, http.MethodPost, "/api/logout", "10.200.200.100:1234", token, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("logout from employee zone = %d, want 204: %s", rec.Code, rec.Body.String())
	}
}

func TestLoginTokenCarriesCurrentVersion(t *testing.T) {
	env := newAuthRouterEnv(t)
	for i := 0; i < 2; i++ {
		if _, err := env.app.Users.BumpTokenVersion(1); err != nil {
			t.Fatal(err)
		}
	}
	token := env.login(t)
	claims, err := utils.ValidateToken(token)
	if err != nil {
		t.Fatal(err)
	}
	if claims.TokenVersion == nil || *claims.TokenVersion != 2 {
		t.Fatalf("login tv = %v, want 2", claims.TokenVersion)
	}
	if rec := env.do(t, http.MethodGet, "/api/users", authRouterAdminAddr, token, ""); rec.Code != http.StatusOK {
		t.Fatalf("token from login after bumps = %d, want 200", rec.Code)
	}
}
