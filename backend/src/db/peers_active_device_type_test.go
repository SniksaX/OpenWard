package db

import (
	"path/filepath"
	"testing"

	"openward/src/types"
)

func TestGetActivePeersIncludesDeviceType(t *testing.T) {
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "active-device-type.db"))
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
	peers := []types.Peer{
		{Name: "desktop-peer", IPAddress: "10.200.200.2", PublicKey: "pk-desktop", Status: "active", DeviceType: types.Desktop, NetworkRole: types.RoleAdmin},
		{Name: "mobile-peer", IPAddress: "10.200.200.100", PublicKey: "pk-mobile", Status: "active", DeviceType: types.Mobile, NetworkRole: types.RoleEmployee},
		{Name: "revoked-peer", IPAddress: "10.200.200.200", PublicKey: "pk-revoked", Status: "revoked", DeviceType: types.Server, NetworkRole: types.RoleGuest},
	}
	for _, peer := range peers {
		if err := app.Peers.AddPeer(peer); err != nil {
			t.Fatalf("AddPeer(%q): %v", peer.Name, err)
		}
	}

	active, err := app.Peers.GetActivePeers()
	if err != nil {
		t.Fatalf("GetActivePeers: %v", err)
	}
	want := map[string]types.DeviceType{"desktop-peer": types.Desktop, "mobile-peer": types.Mobile}
	if len(active) != len(want) {
		t.Fatalf("active peers = %d, want %d: %+v", len(active), len(want), active)
	}
	for _, peer := range active {
		deviceType, ok := want[peer.Name]
		if !ok {
			t.Fatalf("unexpected active peer %q", peer.Name)
		}
		if peer.DeviceType != deviceType {
			t.Fatalf("peer %q device type = %q, want %q", peer.Name, peer.DeviceType, deviceType)
		}
	}
}
