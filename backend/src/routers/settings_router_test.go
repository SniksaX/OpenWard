package routers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"openward/src/db"
	"openward/src/types"
	"openward/src/utils"
)

type settingsTestEnv struct {
	router     *TypeRouter
	app        *db.AppDB
	adminToken string
	userToken  string
}

func newSettingsTestEnv(t *testing.T, metricsToken, allowedEnv string) *settingsTestEnv {
	t.Helper()
	t.Setenv("APP_ENV", "dev")
	t.Setenv("ALLOW_INSECURE_LOCAL", "")
	t.Setenv("TRUSTED_PROXY", "")
	t.Setenv("DB_PATH", t.TempDir()+"/settings-router.db")
	t.Setenv("APP_SECRET", strings.Repeat("s", 40))
	t.Setenv("METRICS_TOKEN", metricsToken)
	t.Setenv("METRICS_ALLOWED_IPS", allowedEnv)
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
	if err := app.Users.InsertUser(types.UserCred{Username: "admin", Email: "admin@ow.test", Password: "x", Role: "admin"}); err != nil {
		t.Fatalf("insert admin: %v", err)
	}
	if err := app.Users.InsertUser(types.UserCred{Username: "bob", Email: "bob@ow.test", Password: "x", Role: "user"}); err != nil {
		t.Fatalf("insert bob: %v", err)
	}
	adminToken, err := utils.GenerateToken(1, "admin", "admin", 0)
	if err != nil {
		t.Fatalf("GenerateToken admin: %v", err)
	}
	userToken, err := utils.GenerateToken(2, "bob", "user", 0)
	if err != nil {
		t.Fatalf("GenerateToken user: %v", err)
	}
	router := CreateRouter(app)
	router.RegisterRouter()
	return &settingsTestEnv{router: router, app: app, adminToken: adminToken, userToken: userToken}
}

func settingsDo(t *testing.T, router *TypeRouter, method, path, remote, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	req.RemoteAddr = remote
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	recorder := httptest.NewRecorder()
	router.RouterMux.ServeHTTP(recorder, req)
	return recorder
}

func putSettingBody(value string) string {
	encoded, _ := json.Marshal(map[string]string{"value": value})
	return string(encoded)
}

func TestSettingsAuthAndIPEnforcement(t *testing.T) {
	env := newSettingsTestEnv(t, strings.Repeat("t", 40), "")
	adminAddr := "10.200.200.5:1234"
	employeeAddr := "10.200.200.100:1234"

	if got := settingsDo(t, env.router, http.MethodGet, "/api/settings", adminAddr, env.adminToken, ""); got.Code != http.StatusOK {
		t.Fatalf("admin GET status = %d, want 200: %s", got.Code, got.Body.String())
	}
	if got := settingsDo(t, env.router, http.MethodGet, "/api/settings", adminAddr, "", ""); got.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET status = %d, want 401", got.Code)
	}
	if got := settingsDo(t, env.router, http.MethodGet, "/api/settings", adminAddr, env.userToken, ""); got.Code != http.StatusForbidden {
		t.Fatalf("non-admin role GET status = %d, want 403", got.Code)
	}
	if got := settingsDo(t, env.router, http.MethodGet, "/api/settings", employeeAddr, env.adminToken, ""); got.Code != http.StatusForbidden {
		t.Fatalf("non-admin zone GET status = %d, want 403", got.Code)
	}
	body := putSettingBody("10.200.200.20")
	if got := settingsDo(t, env.router, http.MethodPut, "/api/settings/metrics_allowed_ips", adminAddr, env.userToken, body); got.Code != http.StatusForbidden {
		t.Fatalf("non-admin role PUT status = %d, want 403", got.Code)
	}
	if got := settingsDo(t, env.router, http.MethodPut, "/api/settings/metrics_allowed_ips", employeeAddr, env.adminToken, body); got.Code != http.StatusForbidden {
		t.Fatalf("non-admin zone PUT status = %d, want 403", got.Code)
	}
	if _, ok, err := env.app.Settings.Get("metrics_allowed_ips"); err != nil || ok {
		t.Fatalf("denied PUT stored setting: ok=%v err=%v", ok, err)
	}
	if events, err := env.app.Settings.RecentEvents(20); err != nil || len(events) != 0 {
		t.Fatalf("denied PUT wrote audit: %+v err=%v", events, err)
	}
}

func TestSettingsValidationAndAudit(t *testing.T) {
	env := newSettingsTestEnv(t, strings.Repeat("t", 40), "")
	adminAddr := "10.200.200.5:1234"
	put := func(key, value string) *httptest.ResponseRecorder {
		return settingsDo(t, env.router, http.MethodPut, "/api/settings/"+key, adminAddr, env.adminToken, putSettingBody(value))
	}
	assertNothingStored := func(label string) {
		t.Helper()
		if _, ok, err := env.app.Settings.Get("metrics_allowed_ips"); err != nil || ok {
			t.Fatalf("%s stored metrics setting: ok=%v err=%v", label, ok, err)
		}
		if events, err := env.app.Settings.RecentEvents(20); err != nil || len(events) != 0 {
			t.Fatalf("%s wrote audit: %+v err=%v", label, events, err)
		}
	}

	if got := settingsDo(t, env.router, http.MethodPut, "/api/settings/unknown", adminAddr, env.adminToken, putSettingBody("x")); got.Code != http.StatusBadRequest {
		t.Fatalf("unknown key status = %d, want 400", got.Code)
	}
	invalidIP := "10.200.200.20,10.200.200.5,10.200.200.20,10.200.200.20/32,not-an-ip"
	got := put("metrics_allowed_ips", invalidIP)
	if got.Code != http.StatusBadRequest {
		t.Fatalf("invalid IP list status = %d, want 400: %s", got.Code, got.Body.String())
	}
	var invalidBody struct {
		Error   string   `json:"error"`
		Reasons []string `json:"reasons"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &invalidBody); err != nil {
		t.Fatalf("invalid IP response: %v", err)
	}
	if len(invalidBody.Reasons) != 4 || invalidBody.Error != "invalid setting value" {
		t.Fatalf("invalid IP body = %+v, want 4 per-entry reasons", invalidBody)
	}
	assertNothingStored("invalid IP list")

	entries := make([]string, 0, 17)
	for octet := 16; octet <= 32; octet++ {
		entries = append(entries, "10.200.200."+itoaTest(octet))
	}
	if got := put("metrics_allowed_ips", strings.Join(entries, ",")); got.Code != http.StatusBadRequest {
		t.Fatalf("17-entry list status = %d, want 400", got.Code)
	}
	assertNothingStored("over-cap list")

	for _, value := range []string{
		"ftp://example.com",
		"example.com",
		"http://",
		"http://user:pass@example.com",
		"http://example.com/a b",
		"https://example.com/" + strings.Repeat("a", 2040),
	} {
		if got := put("grafana_url", value); got.Code != http.StatusBadRequest {
			t.Fatalf("invalid URL %q status = %d, want 400", value, got.Code)
		}
	}
	assertNothingStored("invalid URLs")

	if got := settingsDo(t, env.router, http.MethodPut, "/api/settings/grafana_url", adminAddr, env.adminToken, `{"value":"https://grafana.example.com","extra":1}`); got.Code != http.StatusBadRequest {
		t.Fatalf("unknown JSON field status = %d, want 400", got.Code)
	}
	if got := settingsDo(t, env.router, http.MethodPut, "/api/settings/grafana_url", adminAddr, env.adminToken, `{}`); got.Code != http.StatusBadRequest {
		t.Fatalf("missing value status = %d, want 400", got.Code)
	}
	if got := settingsDo(t, env.router, http.MethodPut, "/api/settings/grafana_url", adminAddr, env.adminToken, `{"value":"https://grafana.example.com"} trailing`); got.Code != http.StatusBadRequest {
		t.Fatalf("trailing JSON status = %d, want 400", got.Code)
	}
	huge := putSettingBody(strings.Repeat("a", 9000))
	if got := settingsDo(t, env.router, http.MethodPut, "/api/settings/grafana_url", adminAddr, env.adminToken, huge); got.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want 413", got.Code)
	}
	assertNothingStored("invalid bodies")

	if got := put("grafana_url", "https://grafana.example.com/"); got.Code != http.StatusOK {
		t.Fatalf("valid URL status = %d: %s", got.Code, got.Body.String())
	}
	if got := put("metrics_allowed_ips", " 10.200.200.20, 10.200.200.60 "); got.Code != http.StatusOK {
		t.Fatalf("valid metrics status = %d: %s", got.Code, got.Body.String())
	}
	if got := put("metrics_allowed_ips", "10.200.200.21"); got.Code != http.StatusOK {
		t.Fatalf("second metrics status = %d: %s", got.Code, got.Body.String())
	}
	if got := put("grafana_url", ""); got.Code != http.StatusOK {
		t.Fatalf("empty URL status = %d: %s", got.Code, got.Body.String())
	}
	got = settingsDo(t, env.router, http.MethodGet, "/api/settings", adminAddr, env.adminToken, "")
	if got.Code != http.StatusOK {
		t.Fatalf("GET settings status = %d", got.Code)
	}
	var payload struct {
		Settings map[string]struct {
			Value  string `json:"value"`
			Source string `json:"source"`
		} `json:"settings"`
		Audit []struct {
			Key      string  `json:"key"`
			OldValue *string `json:"old_value"`
			NewValue *string `json:"new_value"`
			Actor    string  `json:"actor"`
			At       int64   `json:"at"`
		} `json:"audit"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode GET: %v", err)
	}
	if payload.Settings["metrics_allowed_ips"].Value != "10.200.200.21" || payload.Settings["metrics_allowed_ips"].Source != "db" {
		t.Fatalf("metrics setting view = %+v", payload.Settings["metrics_allowed_ips"])
	}
	if payload.Settings["grafana_url"].Value != "" || payload.Settings["grafana_url"].Source != "db" {
		t.Fatalf("empty URL view = %+v", payload.Settings["grafana_url"])
	}
	if len(payload.Audit) != 4 {
		t.Fatalf("audit rows = %d, want 4", len(payload.Audit))
	}
	if payload.Audit[0].Key != "grafana_url" || payload.Audit[0].Actor != "admin" || payload.Audit[0].At == 0 {
		t.Fatalf("newest audit = %+v", payload.Audit[0])
	}
	if payload.Audit[1].OldValue == nil || *payload.Audit[1].OldValue != "10.200.200.20, 10.200.200.60" || payload.Audit[1].NewValue == nil || *payload.Audit[1].NewValue != "10.200.200.21" {
		t.Fatalf("metrics audit change = %+v", payload.Audit[1])
	}
	if payload.Audit[2].OldValue != nil || payload.Audit[2].NewValue == nil || *payload.Audit[2].NewValue != "10.200.200.20, 10.200.200.60" {
		t.Fatalf("first metrics audit = %+v", payload.Audit[2])
	}
}

func TestSettingsPrecedenceAndAuditLimit(t *testing.T) {
	env := newSettingsTestEnv(t, "", "10.200.200.30")
	adminAddr := "10.200.200.5:1234"
	got := settingsDo(t, env.router, http.MethodGet, "/api/settings", adminAddr, env.adminToken, "")
	var first struct {
		Settings map[string]struct {
			Value  string `json:"value"`
			Source string `json:"source"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &first); err != nil {
		t.Fatalf("decode GET: %v", err)
	}
	if first.Settings["metrics_allowed_ips"].Value != "10.200.200.30" || first.Settings["metrics_allowed_ips"].Source != "env" {
		t.Fatalf("env precedence view = %+v", first.Settings["metrics_allowed_ips"])
	}
	if first.Settings["grafana_url"].Source != "default" || first.Settings["grafana_url"].Value != "" {
		t.Fatalf("default URL view = %+v", first.Settings["grafana_url"])
	}
	if got := settingsDo(t, env.router, http.MethodPut, "/api/settings/metrics_allowed_ips", adminAddr, env.adminToken, putSettingBody("10.200.200.20")); got.Code != http.StatusOK {
		t.Fatalf("PUT metrics status = %d", got.Code)
	}
	got = settingsDo(t, env.router, http.MethodGet, "/api/settings", adminAddr, env.adminToken, "")
	if err := json.Unmarshal(got.Body.Bytes(), &first); err != nil {
		t.Fatalf("decode GET: %v", err)
	}
	if first.Settings["metrics_allowed_ips"].Value != "10.200.200.20" || first.Settings["metrics_allowed_ips"].Source != "db" {
		t.Fatalf("db precedence view = %+v", first.Settings["metrics_allowed_ips"])
	}

	for i := 0; i < 22; i++ {
		if _, err := env.app.Settings.Upsert("prometheus_url", fmt.Sprintf("https://prometheus.example.com/%d", i), "admin", time.Unix(1800000000+int64(i), 0)); err != nil {
			t.Fatalf("Upsert audit seed: %v", err)
		}
	}
	got = settingsDo(t, env.router, http.MethodGet, "/api/settings", adminAddr, env.adminToken, "")
	var auditPayload struct {
		Audit []struct {
			Key   string `json:"key"`
			Value string
		} `json:"audit"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &auditPayload); err != nil {
		t.Fatalf("decode audit: %v", err)
	}
	if len(auditPayload.Audit) != 20 {
		t.Fatalf("audit rows = %d, want the newest 20", len(auditPayload.Audit))
	}
}

func TestSettingsAllowlistUpdateWithoutRestart(t *testing.T) {
	metricsToken := strings.Repeat("t", 40)
	env := newSettingsTestEnv(t, metricsToken, "10.200.200.30")
	adminAddr := "10.200.200.5:1234"
	metrics := func(remote, token string) int {
		t.Helper()
		return settingsDo(t, env.router, http.MethodGet, "/metrics", remote, token, "").Code
	}
	if code := metrics("10.200.200.30:1234", metricsToken); code != http.StatusOK {
		t.Fatalf("env-allowed scraper status = %d, want 200", code)
	}
	if code := metrics("10.200.200.20:1234", metricsToken); code != http.StatusForbidden {
		t.Fatalf("unlisted scraper status = %d, want 403", code)
	}
	if got := settingsDo(t, env.router, http.MethodPut, "/api/settings/metrics_allowed_ips", adminAddr, env.adminToken, putSettingBody("10.200.200.20")); got.Code != http.StatusOK {
		t.Fatalf("PUT metrics status = %d: %s", got.Code, got.Body.String())
	}
	if code := metrics("10.200.200.20:1234", metricsToken); code != http.StatusOK {
		t.Fatalf("newly allowed scraper status = %d, want 200 without restart", code)
	}
	if code := metrics("10.200.200.20:1234", ""); code != http.StatusForbidden {
		t.Fatalf("newly allowed scraper without token = %d, want 403", code)
	}
	if code := metrics("10.200.200.30:1234", metricsToken); code != http.StatusForbidden {
		t.Fatalf("env scraper after DB override = %d, want 403", code)
	}
	// A fresh router must read the persisted DB allowlist rather than the env.
	restarted := CreateRouter(env.app)
	restarted.RegisterRouter()
	if got := settingsDo(t, restarted, http.MethodGet, "/metrics", "10.200.200.20:1234", metricsToken, ""); got.Code != http.StatusOK {
		t.Fatalf("persisted DB allowlist after restart = %d, want 200", got.Code)
	}
	if got := settingsDo(t, restarted, http.MethodGet, "/metrics", "10.200.200.30:1234", metricsToken, ""); got.Code != http.StatusForbidden {
		t.Fatalf("env allowlist after restart = %d, want 403", got.Code)
	}
	if got := settingsDo(t, env.router, http.MethodPut, "/api/settings/metrics_allowed_ips", adminAddr, env.adminToken, putSettingBody("")); got.Code != http.StatusOK {
		t.Fatalf("clear metrics status = %d: %s", got.Code, got.Body.String())
	}
	if code := metrics("10.200.200.20:1234", metricsToken); code != http.StatusForbidden {
		t.Fatalf("scraper after clear = %d, want 403", code)
	}
}

func itoaTest(value int) string {
	if value < 10 {
		return string(rune('0' + value))
	}
	return string(rune('0'+value/10)) + string(rune('0'+value%10))
}
