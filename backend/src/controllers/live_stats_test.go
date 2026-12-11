package controllers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"openward/src/db"
	"openward/src/services"
	"openward/src/types"
)

type peersResponse struct {
	Peers []types.Peer `json:"peers"`
}

func newLiveStatsFixture(t *testing.T) (*db.AppDB, int) {
	t.Helper()
	t.Setenv("DB_PATH", t.TempDir()+"/live-stats.db")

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
	if err := app.Users.InsertUser(types.UserCred{
		Username: "alice",
		Email:    "alice@ow.net",
		Password: "not-a-real-hash-but-long-enough-ok",
		Role:     "standard",
	}); err != nil {
		t.Fatalf("InsertUser: %v", err)
	}
	var uid int
	if err := app.SQL.QueryRow(`SELECT id FROM users WHERE email = ?`, "alice@ow.net").Scan(&uid); err != nil {
		t.Fatalf("select user id: %v", err)
	}

	peers := []types.Peer{
		{UserID: &uid, Name: "live-peer", IPAddress: "10.200.200.2", PublicKey: "pk-live-1", Status: "active", DeviceType: types.Desktop, NetworkRole: types.RoleAdmin},
		{UserID: &uid, Name: "db-only", IPAddress: "10.200.200.100", PublicKey: "pk-db-2", Status: "active", DeviceType: types.Mobile, NetworkRole: types.RoleEmployee},
	}
	for _, peer := range peers {
		if err := app.Peers.AddPeer(peer); err != nil {
			t.Fatalf("AddPeer(%q): %v", peer.Name, err)
		}
	}
	return app, uid
}

func TestPeerListsMergeLiveStatsReadOnly(t *testing.T) {
	app, uid := newLiveStatsFixture(t)
	svc := services.NewPeerService(app.Peers)

	const (
		wantHandshake = int64(1700000000)
		wantRX        = uint64(1111)
		wantTX        = uint64(2222)
		wantEndpoint  = "203.0.113.9:51820"
	)
	liveStats := []types.LivePeerStats{{
		PublicKey:     "pk-live-1",
		Endpoint:      wantEndpoint,
		LastHandshake: wantHandshake,
		TransferRX:    wantRX,
		TransferTX:    wantTX,
	}}

	tests := []struct {
		name      string
		liveStats func() ([]types.LivePeerStats, error)
		handler   func(*PeersController) http.HandlerFunc
		pathID    string
		wantLive  bool
	}{
		{
			name:      "all peers merge live handshake and traffic",
			liveStats: func() ([]types.LivePeerStats, error) { return liveStats, nil },
			handler:   func(c *PeersController) http.HandlerFunc { return c.GetAllPeers },
			wantLive:  true,
		},
		{
			name:      "per-user peers merge live handshake and traffic",
			liveStats: func() ([]types.LivePeerStats, error) { return liveStats, nil },
			handler:   func(c *PeersController) http.HandlerFunc { return c.GetUserPeers },
			pathID:    strconv.Itoa(uid),
			wantLive:  true,
		},
		{
			name:      "wgctrl failure falls back to database values",
			liveStats: func() ([]types.LivePeerStats, error) { return nil, errors.New("wgctrl unavailable") },
			handler:   func(c *PeersController) http.HandlerFunc { return c.GetAllPeers },
			wantLive:  false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := &PeersController{Service: svc, LiveStats: tc.liveStats}
			req := httptest.NewRequest(http.MethodGet, "/api/peers", nil)
			if tc.pathID != "" {
				req.SetPathValue("id", tc.pathID)
			}
			rec := httptest.NewRecorder()
			tc.handler(ctrl)(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
			}
			var resp peersResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("decode response: %v; body=%s", err, rec.Body.String())
			}
			var livePeer *types.Peer
			for i := range resp.Peers {
				if resp.Peers[i].PublicKey == "pk-live-1" {
					livePeer = &resp.Peers[i]
				}
			}
			if livePeer == nil {
				t.Fatalf("pk-live-1 missing from response: %s", rec.Body.String())
			}
			if tc.wantLive {
				if livePeer.LastHandshake != wantHandshake || livePeer.TransferRX != wantRX || livePeer.TransferTX != wantTX || livePeer.LastEndpoint != wantEndpoint {
					t.Fatalf("live stats not merged: %+v", *livePeer)
				}
			} else if livePeer.LastHandshake != 0 || livePeer.TransferRX != 0 || livePeer.TransferTX != 0 || livePeer.LastEndpoint != "" {
				t.Fatalf("expected database fallback values, got %+v", *livePeer)
			}

			// The merge must be read-only: the stored row keeps its DB values.
			var storedHandshake int64
			var storedRX, storedTX uint64
			if err := app.SQL.QueryRow(`SELECT last_handshake, transfer_rx, transfer_tx FROM peers WHERE public_key = 'pk-live-1'`).Scan(&storedHandshake, &storedRX, &storedTX); err != nil {
				t.Fatalf("read stored peer: %v", err)
			}
			if storedHandshake != 0 || storedRX != 0 || storedTX != 0 {
				t.Fatalf("live merge wrote to the database: handshake=%d rx=%d tx=%d", storedHandshake, storedRX, storedTX)
			}
		})
	}
}
