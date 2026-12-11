package services

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"openward/src/db"
	"openward/src/types"
)

func newRevokeFixture(t *testing.T) (*PeerService, *db.AppDB, string) {
	t.Helper()
	t.Setenv("APP_ENV", "dev")
	configPath := filepath.Join(t.TempDir(), "wg0.conf")
	t.Setenv("WG_CONFIG_PATH", configPath)
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "revoke.db"))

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
	return NewPeerService(app.Peers), app, configPath
}

func TestRevokePeerRefusesAlreadyRevoked(t *testing.T) {
	const (
		publicKey = "pk-revoke-test-0000000000000000000000000="
		activeIP  = "10.200.200.200"
		revokedIP = "10.200.200.200-rev-1"
	)

	tests := []struct {
		name       string
		seed       *types.Peer
		wantErrSub string
		wantStatus string
		wantIP     string
		wantConfig bool
	}{
		{
			name:       "active peer is revoked once",
			seed:       &types.Peer{Name: "active-peer", IPAddress: activeIP, PublicKey: publicKey, Status: "active", DeviceType: types.Desktop, NetworkRole: types.RoleGuest},
			wantStatus: "revoked",
			wantConfig: true,
		},
		{
			name:       "already revoked peer is refused",
			seed:       &types.Peer{Name: "revoked-peer", IPAddress: revokedIP, PublicKey: publicKey, Status: "revoked", DeviceType: types.Desktop, NetworkRole: types.RoleGuest},
			wantErrSub: "already revoked",
			wantStatus: "revoked",
			wantIP:     revokedIP,
			wantConfig: false,
		},
		{
			name:       "unknown peer is refused",
			seed:       nil,
			wantErrSub: "failed to look up peer",
			wantConfig: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc, app, configPath := newRevokeFixture(t)
			if tc.seed != nil {
				if err := app.Peers.AddPeer(*tc.seed); err != nil {
					t.Fatalf("AddPeer: %v", err)
				}
			}

			err := svc.RevokePeer(publicKey)
			if tc.wantErrSub != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErrSub) {
					t.Fatalf("RevokePeer error = %v, want substring %q", err, tc.wantErrSub)
				}
			} else if err != nil {
				t.Fatalf("RevokePeer error = %v, want nil", err)
			}

			if tc.seed == nil {
				if _, statErr := os.Stat(configPath); !os.IsNotExist(statErr) {
					t.Fatalf("wg0.conf was written for an unknown peer (stat err=%v)", statErr)
				}
				return
			}

			var status, ip string
			if err := app.SQL.QueryRow(`SELECT status, ip_address FROM peers WHERE public_key = ?`, publicKey).Scan(&status, &ip); err != nil {
				t.Fatalf("read stored peer: %v", err)
			}
			if status != tc.wantStatus {
				t.Fatalf("status = %q, want %q", status, tc.wantStatus)
			}
			if tc.wantIP != "" && ip != tc.wantIP {
				t.Fatalf("ip = %q, want %q", ip, tc.wantIP)
			}
			if tc.seed.Status == "active" {
				if !regexp.MustCompile(`-rev-\d+$`).MatchString(ip) || strings.Count(ip, "-rev-") != 1 {
					t.Fatalf("released IP = %q, want exactly one -rev-N suffix", ip)
				}
			}

			_, statErr := os.Stat(configPath)
			if tc.wantConfig && statErr != nil {
				t.Fatalf("expected wg0.conf to be written: %v", statErr)
			}
			if !tc.wantConfig && !os.IsNotExist(statErr) {
				t.Fatalf("wg0.conf must not be written for a refused revoke (stat err=%v)", statErr)
			}

			// A second revoke of a now-revoked peer must be refused before any
			// kernel/config work: DB row and wg0.conf stay untouched.
			if tc.seed.Status == "active" {
				beforeConfig, err := os.ReadFile(configPath)
				if err != nil {
					t.Fatalf("read wg0.conf before second revoke: %v", err)
				}
				beforeInfo, err := os.Stat(configPath)
				if err != nil {
					t.Fatalf("stat wg0.conf before second revoke: %v", err)
				}

				err = svc.RevokePeer(publicKey)
				if err == nil || !strings.Contains(err.Error(), "already revoked") {
					t.Fatalf("second RevokePeer error = %v, want %q", err, "already revoked")
				}

				afterConfig, err := os.ReadFile(configPath)
				if err != nil {
					t.Fatalf("read wg0.conf after second revoke: %v", err)
				}
				afterInfo, err := os.Stat(configPath)
				if err != nil {
					t.Fatalf("stat wg0.conf after second revoke: %v", err)
				}
				if string(beforeConfig) != string(afterConfig) {
					t.Fatal("wg0.conf changed on a refused revoke")
				}
				if !beforeInfo.ModTime().Equal(afterInfo.ModTime()) {
					t.Fatal("wg0.conf was rewritten on a refused revoke")
				}

				var statusAfter, ipAfter string
				if err := app.SQL.QueryRow(`SELECT status, ip_address FROM peers WHERE public_key = ?`, publicKey).Scan(&statusAfter, &ipAfter); err != nil {
					t.Fatalf("read stored peer after second revoke: %v", err)
				}
				if statusAfter != status || ipAfter != ip {
					t.Fatalf("peer row changed on refused revoke: status=%q ip=%q (want %q %q)", statusAfter, ipAfter, status, ip)
				}

				var events int
				if err := app.SQL.QueryRow(`SELECT COUNT(*) FROM peer_events`).Scan(&events); err != nil {
					t.Fatalf("count peer_events: %v", err)
				}
				if events != 1 {
					t.Fatalf("peer_events = %d, want 1 (refused revoke must not log an event)", events)
				}
			}
		})
	}
}
