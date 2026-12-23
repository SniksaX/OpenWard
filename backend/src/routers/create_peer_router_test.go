package routers

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

func newKey(t *testing.T) wgtypes.Key {
	t.Helper()
	key, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func createPeerBody(publicKey string) string {
	body, _ := json.Marshal(map[string]any{
		"name": "phone", "public_key": publicKey, "device_type": "mobile", "network_role": "guest",
	})
	return string(body)
}

// newCreatePeerEnv runs in dev mode, where the kernel is never called. The
// written wg0.conf stands for the live state.
func newCreatePeerEnv(t *testing.T) (env *authRouterEnv, token, confPath string, server wgtypes.Key) {
	t.Helper()
	env = newAuthRouterEnv(t)
	server = newKey(t)
	confPath = filepath.Join(t.TempDir(), "wg0.conf")
	t.Setenv("WG_CONFIG_PATH", confPath)
	t.Setenv("WG_SERVER_PRIVATE_KEY", server.String())
	t.Setenv("WG_SERVER_PUBLIC_KEY", server.PublicKey().String())
	t.Setenv("WG_SERVER_ENDPOINT", "vpn.example.test:51820")
	return env, env.login(t), confPath, server
}

func TestCreatePeerStoresBrowserKeyOnly(t *testing.T) {
	env, token, confPath, server := newCreatePeerEnv(t)
	publicKey := newKey(t).PublicKey().String()

	rec := env.do(t, http.MethodPost, "/api/createPeer", authRouterAdminAddr, token, createPeerBody(publicKey))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var response struct {
		ClientConfig string `json:"client_config"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	want := "[Interface]\nPrivateKey = <PRIVATE_KEY>\nAddress = 10.200.200.200/24\nDNS = 1.1.1.1, 1.0.0.1\n\n[Peer]\nPublicKey = " +
		server.PublicKey().String() + "\nEndpoint = vpn.example.test:51820\nAllowedIPs = 10.200.200.0/24\nPersistentKeepalive = 25"
	if response.ClientConfig != want {
		t.Fatalf("client_config = %q\nwant %q", response.ClientConfig, want)
	}

	var stored string
	var config sql.NullString
	if err := env.app.SQL.QueryRow(`SELECT public_key, client_config FROM peers`).Scan(&stored, &config); err != nil {
		t.Fatal(err)
	}
	if stored != publicKey {
		t.Fatalf("stored public key = %q, want %q", stored, publicKey)
	}
	if config.Valid {
		t.Fatalf("client_config was stored: %q", config.String)
	}
	conf, err := os.ReadFile(confPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(conf), "PublicKey = "+publicKey) {
		t.Fatal("wg0.conf lacks the new peer")
	}
}

func TestCreatePeerRejectsPublicKey(t *testing.T) {
	env, token, confPath, server := newCreatePeerEnv(t)
	valid := newKey(t).PublicKey().String()
	raw, _ := base64.StdEncoding.DecodeString(valid)

	// 32 bytes leave two unused bits in the last character: setting one gives a
	// second spelling of the same key.
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	last := strings.IndexByte(alphabet, valid[42])
	nonCanonical := valid[:42] + string(alphabet[last|1]) + "="

	bodies := map[string]string{
		"missing":       `{"name":"phone","device_type":"mobile","network_role":"guest"}`,
		"empty":         createPeerBody(""),
		"not base64":    createPeerBody(strings.Repeat("!", 44)),
		"31 bytes":      createPeerBody(base64.StdEncoding.EncodeToString(raw[:31])),
		"33 bytes":      createPeerBody(base64.StdEncoding.EncodeToString(append(raw[:32:32], 1))),
		"no padding":    createPeerBody(strings.TrimRight(valid, "=")),
		"line break":    createPeerBody(valid + "\n"),
		"space":         createPeerBody(" " + valid),
		"non canonical": createPeerBody(nonCanonical),
		"zero":          createPeerBody(wgtypes.Key{}.String()),
		"server key":    createPeerBody(server.PublicKey().String()),
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			rec := env.do(t, http.MethodPost, "/api/createPeer", authRouterAdminAddr, token, body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
		})
	}
	// The private key decides when WG_SERVER_PUBLIC_KEY is missing or wrong.
	t.Setenv("WG_SERVER_PUBLIC_KEY", "")
	if rec := env.do(t, http.MethodPost, "/api/createPeer", authRouterAdminAddr, token, createPeerBody(server.PublicKey().String())); rec.Code != http.StatusBadRequest {
		t.Fatalf("server key without WG_SERVER_PUBLIC_KEY: status = %d, want 400", rec.Code)
	}

	var n int
	if err := env.app.SQL.QueryRow(`SELECT COUNT(*) FROM peers`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d peers written by refused requests", n)
	}
	if _, err := os.Stat(confPath); !os.IsNotExist(err) {
		t.Fatalf("a refused request wrote wg0.conf (stat err=%v)", err)
	}
}

func TestCreatePeerRefusesKnownPublicKey(t *testing.T) {
	env, token, confPath, _ := newCreatePeerEnv(t)
	publicKey := newKey(t).PublicKey().String()
	create := func() int {
		return env.do(t, http.MethodPost, "/api/createPeer", authRouterAdminAddr, token, createPeerBody(publicKey)).Code
	}
	if code := create(); code != http.StatusCreated {
		t.Fatalf("first create = %d", code)
	}
	assertConflict := func(name string) {
		t.Helper()
		before, err := os.ReadFile(confPath)
		if err != nil {
			t.Fatal(err)
		}
		// Outside dev mode a kernel call fails here (no wg0) with status 500, so
		// 409 also proves the live interface is not reached.
		t.Setenv("APP_ENV", "production")
		if code := create(); code != http.StatusConflict {
			t.Fatalf("%s duplicate = %d, want 409", name, code)
		}
		t.Setenv("APP_ENV", "dev")
		after, err := os.ReadFile(confPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) {
			t.Fatalf("%s duplicate changed wg0.conf", name)
		}
		var peers, events int
		if err := env.app.SQL.QueryRow(`SELECT (SELECT COUNT(*) FROM peers), (SELECT COUNT(*) FROM peer_events WHERE action = 'created')`).Scan(&peers, &events); err != nil {
			t.Fatal(err)
		}
		if peers != 1 || events != 1 {
			t.Fatalf("%s duplicate left peers=%d created events=%d, want 1 and 1", name, peers, events)
		}
	}
	assertConflict("active")

	// The metrics test covers the escaped route; here the row state matters.
	if _, err := env.app.SQL.Exec(`UPDATE peers SET status = 'revoked', ip_address = ip_address || '-rev-1'`); err != nil {
		t.Fatal(err)
	}
	assertConflict("revoked")
}

func TestPeerConfigRouteIsGone(t *testing.T) {
	env, token, _, _ := newCreatePeerEnv(t)
	// With a real dashboard on disk, the static fallback must not answer 200.
	dist := t.TempDir()
	if err := os.WriteFile(filepath.Join(dist, "index.html"), []byte("dashboard"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SERVE_DIR", dist)
	path := fmt.Sprintf("/api/peers/%s/config", strings.Repeat("a", 43)+"%3D")
	if rec := env.do(t, http.MethodGet, path, authRouterAdminAddr, token, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
	if rec := env.do(t, http.MethodGet, "/dashboard/", authRouterAdminAddr, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("dashboard status = %d, want 200", rec.Code)
	}
}
