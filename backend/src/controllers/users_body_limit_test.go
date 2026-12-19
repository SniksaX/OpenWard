package controllers

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"openward/src/db"
	"openward/src/services"
	"openward/src/types"
	"openward/src/utils"
)

func newTestUsersController(t *testing.T) (*UsersController, *db.AppDB, int) {
	t.Helper()
	t.Setenv("DB_PATH", t.TempDir()+"/body-limit.db")

	app, err := db.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = app.SQL.Close() })
	if err := app.Users.CreateTable(); err != nil {
		t.Fatalf("users CreateTable: %v", err)
	}
	if err := app.Peers.CreateTable(); err != nil {
		t.Fatalf("peers CreateTable: %v", err)
	}
	if err := app.Peers.AddPeer(types.Peer{
		Name:        "claim-me",
		IPAddress:   "10.200.200.200",
		PublicKey:   "pk-claim-test-0000000000000000000000000=",
		Status:      "active",
		DeviceType:  types.Desktop,
		NetworkRole: types.RoleGuest,
	}); err != nil {
		t.Fatalf("AddPeer: %v", err)
	}
	claim, err := app.Peers.GetPeerByIP("10.200.200.200")
	if err != nil {
		t.Fatalf("GetPeerByIP: %v", err)
	}

	return &UsersController{Repo: app.Users, PeersRepo: app.Peers, DB: app.SQL, LoginLimiter: services.NewLoginLimiter()}, app, claim.ID
}

func TestOversizedUnauthenticatedBodyReturns413(t *testing.T) {
	ctrl, _, _ := newTestUsersController(t)
	oversized := `{"pad":"` + strings.Repeat("a", (1<<20)+1) + `"}`

	tests := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{name: "claim", handler: ctrl.ClaimAccount},
		{name: "login", handler: ctrl.Login},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(oversized))
			rec := httptest.NewRecorder()
			tc.handler(rec, req)

			if rec.Code != http.StatusRequestEntityTooLarge {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusRequestEntityTooLarge, rec.Body.String())
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json" {
				t.Fatalf("Content-Type = %q, want application/json", got)
			}
			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("response is not JSON: %v; body=%s", err, rec.Body.String())
			}
			if body["error"] != "request body too large" {
				t.Fatalf("error = %q, want %q", body["error"], "request body too large")
			}
		})
	}
}

func TestNormalClaimBodyStillWorks(t *testing.T) {
	ctrl, app, peerID := newTestUsersController(t)
	t.Setenv("APP_SECRET", strings.Repeat("s", 32))
	if err := utils.InitSecret(); err != nil {
		t.Fatalf("InitSecret: %v", err)
	}
	payload := fmt.Sprintf(`{"peer_id":%d,"username":"alice","email":"alice@ow.net","password":"correct horse battery"}`, peerID)

	req := httptest.NewRequest(http.MethodPost, "/api/auth/claim", strings.NewReader(payload))
	req.RemoteAddr = "10.200.200.200:4321"
	rec := httptest.NewRecorder()
	ctrl.ClaimAccount(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusCreated, rec.Body.String())
	}
	var resp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response is not JSON: %v; body=%s", err, rec.Body.String())
	}
	if resp["token"] == "" {
		t.Fatal("claim response has an empty token")
	}

	var userID sql.NullInt64
	if err := app.SQL.QueryRow(`SELECT user_id FROM peers WHERE public_key = ?`, "pk-claim-test-0000000000000000000000000=").Scan(&userID); err != nil {
		t.Fatalf("read claimed peer: %v", err)
	}
	if !userID.Valid || userID.Int64 == 0 {
		t.Fatalf("peer was not claimed by the new user: user_id=%v", userID)
	}
}
