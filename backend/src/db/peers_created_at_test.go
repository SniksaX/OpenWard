package db

import (
	"path/filepath"
	"testing"
	"time"

	"openward/src/types"
)

func TestGetActivePeersParsesCreatedAt(t *testing.T) {
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "created-at.db"))
	app, err := InitDB()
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
		Name: "default-time", IPAddress: "10.200.200.2", PublicKey: "pk-default",
		Status: "active", DeviceType: types.Desktop, NetworkRole: types.RoleAdmin,
	}); err != nil {
		t.Fatalf("AddPeer: %v", err)
	}
	if _, err := app.SQL.Exec(`INSERT INTO peers (name, ip_address, public_key, status, device_type, network_role, created_at) VALUES ('null-time', '10.200.200.100', 'pk-null', 'active', 'mobile', 'employee', NULL)`); err != nil {
		t.Fatalf("insert null created_at: %v", err)
	}
	if _, err := app.SQL.Exec(`INSERT INTO peers (name, ip_address, public_key, status, device_type, network_role, created_at) VALUES ('bad-time', '10.200.200.101', 'pk-bad', 'active', 'mobile', 'employee', 'not-a-date')`); err != nil {
		t.Fatalf("insert bad created_at: %v", err)
	}
	before := time.Now().Add(-time.Minute)
	active, err := app.Peers.GetActivePeers()
	if err != nil {
		t.Fatalf("GetActivePeers: %v", err)
	}
	if len(active) != 3 {
		t.Fatalf("active peers = %d, want 3", len(active))
	}
	for _, peer := range active {
		switch peer.Name {
		case "default-time":
			if peer.CreatedAt.IsZero() {
				t.Fatal("default created_at was not parsed")
			}
			if peer.CreatedAt.Before(before) || peer.CreatedAt.After(time.Now().Add(time.Minute)) {
				t.Fatalf("created_at = %v, want near now", peer.CreatedAt)
			}
		case "null-time", "bad-time":
			if !peer.CreatedAt.IsZero() {
				t.Fatalf("%s created_at = %v, want zero so it is omitted", peer.Name, peer.CreatedAt)
			}
		default:
			t.Fatalf("unexpected peer %q", peer.Name)
		}
	}
}
