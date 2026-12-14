package services

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"openward/src/db"
	"openward/src/host"
	"openward/src/types"
)

func TestSyncWgConfigRecordsState(t *testing.T) {
	t.Setenv("APP_ENV", "dev")
	t.Setenv("WG_CONFIG_PATH", filepath.Join(t.TempDir(), "wg0.conf"))
	t.Setenv("WG_SERVER_PRIVATE_KEY", "TEST_SERVER_PRIVATE_KEY_PLACEHOLDER")
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "sync-state.db"))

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
		Name: "state-peer", IPAddress: "10.200.200.2", PublicKey: "pk-state-peer",
		Status: "active", DeviceType: types.Desktop, NetworkRole: types.RoleAdmin,
	}); err != nil {
		t.Fatalf("AddPeer: %v", err)
	}

	host.RecordWGConfigSync(false, time.Unix(0, 0))
	before := time.Now().Unix()
	if err := SyncWgConfig(app.Peers); err != nil {
		t.Fatalf("SyncWgConfig success path: %v", err)
	}
	ok, timestamp := host.WGConfigSyncState()
	if !ok {
		t.Fatal("successful sync did not record success")
	}
	if timestamp < before {
		t.Fatalf("sync timestamp = %d, want >= %d", timestamp, before)
	}

	host.RecordWGConfigSync(true, time.Unix(0, 0))
	if err := app.SQL.Close(); err != nil {
		t.Fatalf("close database: %v", err)
	}
	if err := SyncWgConfig(app.Peers); err == nil {
		t.Fatal("SyncWgConfig with closed database returned nil")
	}
	if ok, _ := host.WGConfigSyncState(); ok {
		t.Fatal("failed sync did not record failure")
	}
}

func TestSyncWgConfigRecordsMissingConfigPathFailure(t *testing.T) {
	t.Setenv("APP_ENV", "dev")
	t.Setenv("WG_CONFIG_PATH", filepath.Join(t.TempDir(), "missing", "wg0.conf"))
	t.Setenv("WG_SERVER_PRIVATE_KEY", "TEST_SERVER_PRIVATE_KEY_PLACEHOLDER")
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "sync-state-failure.db"))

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

	host.RecordWGConfigSync(true, time.Unix(0, 0))
	if err := SyncWgConfig(app.Peers); err == nil {
		t.Fatal("SyncWgConfig with missing directory returned nil")
	} else if !strings.Contains(err.Error(), "failed to create tmp config file") {
		t.Fatalf("unexpected error: %v", err)
	}
	if ok, _ := host.WGConfigSyncState(); ok {
		t.Fatal("failed sync did not record failure")
	}
}
