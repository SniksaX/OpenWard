package services

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"openward/src/db"
	"openward/src/types"
)

func TestConcurrentSyncWgConfigWritesCompleteFile(t *testing.T) {
	configDir := t.TempDir()
	targetFile := filepath.Join(configDir, "wg0.conf")
	t.Setenv("APP_ENV", "dev")
	t.Setenv("WG_CONFIG_PATH", targetFile)
	t.Setenv("WG_SERVER_PRIVATE_KEY", "TEST_SERVER_PRIVATE_KEY_PLACEHOLDER")
	t.Setenv("WG_EGRESS_IFACE", "eth0")
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "sync-concurrency.db"))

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
		{Name: "concurrent-admin", IPAddress: "10.200.200.2", PublicKey: "pk-concurrent-admin-000000000000000000==", Status: "active", DeviceType: types.Desktop, NetworkRole: types.RoleAdmin},
		{Name: "concurrent-employee", IPAddress: "10.200.200.100", PublicKey: "pk-concurrent-employee-000000000000000=", Status: "active", DeviceType: types.Mobile, NetworkRole: types.RoleEmployee},
		{Name: "concurrent-guest", IPAddress: "10.200.200.200", PublicKey: "pk-concurrent-guest-00000000000000000==", Status: "active", DeviceType: types.Server, NetworkRole: types.RoleGuest},
	}
	for _, peer := range peers {
		if err := app.Peers.AddPeer(peer); err != nil {
			t.Fatalf("AddPeer(%q): %v", peer.Name, err)
		}
	}

	const goroutines = 8
	const iterations = 10
	errCh := make(chan error, goroutines*iterations)
	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				if err := SyncWgConfig(app.Peers); err != nil {
					errCh <- err
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent SyncWgConfig returned error: %v", err)
	}

	body, err := os.ReadFile(targetFile)
	if err != nil {
		t.Fatalf("read final wg0.conf: %v", err)
	}
	content := string(body)
	if n := strings.Count(content, "[Peer]"); n != len(peers) {
		t.Fatalf("[Peer] count = %d, want %d: final file is not complete", n, len(peers))
	}
	for _, peer := range peers {
		if !strings.Contains(content, "PublicKey = "+peer.PublicKey) {
			t.Fatalf("final wg0.conf is missing %q", peer.PublicKey)
		}
		if !strings.Contains(content, "AllowedIPs = "+peer.IPAddress+"/32") {
			t.Fatalf("final wg0.conf is missing AllowedIPs for %q", peer.IPAddress)
		}
	}
	if !strings.HasSuffix(content, "\n") {
		t.Fatal("final wg0.conf does not end with a newline")
	}

	info, err := os.Stat(targetFile)
	if err != nil {
		t.Fatalf("stat final wg0.conf: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Fatalf("final wg0.conf mode = %04o, want 0600", perm)
	}

	entries, err := os.ReadDir(configDir)
	if err != nil {
		t.Fatalf("read config dir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "wg0.conf" {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Fatalf("leftover temp files in config dir: %v", names)
	}
}
