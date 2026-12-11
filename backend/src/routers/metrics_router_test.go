package routers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"openward/src/db"
	"openward/src/metrics"
	"openward/src/stats"
	"openward/src/types"
)

type routerLive struct {
	stats []types.LivePeerStats
	err   error
}

func (f routerLive) LivePeerStats() ([]types.LivePeerStats, error) {
	return f.stats, f.err
}

func newMetricsRouter(t *testing.T) *TypeRouter {
	t.Helper()
	t.Setenv("DB_PATH", t.TempDir()+"/router-metrics.db")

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

	peers := []types.Peer{
		{Name: "admin-peer", IPAddress: "10.200.200.2", PublicKey: "pk-admin", Status: "active", DeviceType: types.Desktop, NetworkRole: types.RoleAdmin},
		{Name: "employee-peer", IPAddress: "10.200.200.100", PublicKey: "pk-employee", Status: "active", DeviceType: types.Mobile, NetworkRole: types.RoleEmployee},
	}
	for _, peer := range peers {
		if err := app.Peers.AddPeer(peer); err != nil {
			t.Fatalf("AddPeer(%q): %v", peer.Name, err)
		}
	}

	router := CreateRouter(app)
	handshake := time.Now().Add(-45 * time.Second).Unix()
	router.Metrics = metrics.New(stats.Collector{
		Peers: app.Peers,
		Live: routerLive{stats: []types.LivePeerStats{
			{PublicKey: "pk-admin", LastHandshake: handshake, TransferRX: 1024, TransferTX: 2048},
		}},
	})
	router.RegisterRouter()
	return router
}

func TestMetricsEndpointRequiresAdminIP(t *testing.T) {
	router := newMetricsRouter(t)

	tests := []struct {
		name       string
		remoteAddr string
		wantStatus int
	}{
		{name: "admin zone", remoteAddr: "10.200.200.5:1234", wantStatus: http.StatusOK},
		{name: "employee zone", remoteAddr: "10.200.200.100:1234", wantStatus: http.StatusForbidden},
		{name: "public address", remoteAddr: "8.8.8.8:1234", wantStatus: http.StatusForbidden},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
			req.RemoteAddr = tc.remoteAddr
			rec := httptest.NewRecorder()
			router.RouterMux.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantStatus == http.StatusOK {
				t.Logf("metrics body:\n%s", rec.Body.String())
				for _, name := range []string{
					"openward_peers_active",
					"openward_peer_last_handshake_age_seconds",
					"openward_peer_receive_bytes_total",
					"openward_peer_transmit_bytes_total",
					"openward_wireguard_scrape_success",
				} {
					if !strings.Contains(rec.Body.String(), name) {
						t.Fatalf("metrics body is missing %s:\n%s", name, rec.Body.String())
					}
				}
			}
		})
	}
}

func TestMetricsRouteLabelUsesMuxPattern(t *testing.T) {
	router := newMetricsRouter(t)

	const publicKey = "pk-SECRET-PUBLIC-KEY-1234"
	req := httptest.NewRequest(http.MethodGet, "/api/peers/"+publicKey+"/config", nil)
	req.RemoteAddr = "10.200.200.5:1234"
	rec := httptest.NewRecorder()
	router.RouterMux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}

	metricsReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	metricsReq.RemoteAddr = "10.200.200.5:1234"
	metricsRec := httptest.NewRecorder()
	router.RouterMux.ServeHTTP(metricsRec, metricsReq)
	body := metricsRec.Body.String()

	if strings.Contains(body, publicKey) {
		t.Fatalf("metrics body leaks the raw public key path:\n%s", body)
	}
	if !strings.Contains(body, `route="/api/peers/{publicKey}/config"`) {
		t.Fatalf("metrics body lacks the mux pattern route label:\n%s", body)
	}
	if !strings.Contains(body, `code="401"`) {
		t.Fatalf("metrics body lacks the 401 status label:\n%s", body)
	}
}
