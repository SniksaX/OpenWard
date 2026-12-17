package db

import (
	"path/filepath"
	"testing"
	"time"
)

func TestEndpointIPsObserveAndPrune(t *testing.T) {
	path := filepath.Join(t.TempDir(), "endpoint-ips.db")
	t.Setenv("DB_PATH", path)
	app, err := InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	defer app.SQL.Close()
	if err := app.EndpointIPs.CreateTable(); err != nil {
		t.Fatalf("Endpoints CreateTable: %v", err)
	}

	now := time.Unix(1800000000, 0)
	lookback := 30 * 24 * time.Hour

	isNew, err := app.EndpointIPs.ObserveEndpointIP(1, "203.0.113.1", now, lookback)
	if err != nil || isNew {
		t.Fatalf("first IP: isNew=%v err=%v, want not new", isNew, err)
	}
	isNew, err = app.EndpointIPs.ObserveEndpointIP(1, "203.0.113.1", now.Add(time.Hour), lookback)
	if err != nil || isNew {
		t.Fatalf("repeat IP: isNew=%v err=%v, want not new", isNew, err)
	}
	isNew, err = app.EndpointIPs.ObserveEndpointIP(1, "203.0.113.2", now.Add(2*time.Hour), lookback)
	if err != nil || !isNew {
		t.Fatalf("second IP: isNew=%v err=%v, want new", isNew, err)
	}

	var firstSeen, lastSeen int64
	if err := app.SQL.QueryRow(`SELECT first_seen, last_seen FROM peer_endpoint_ips WHERE peer_id = 1 AND ip = '203.0.113.1'`).Scan(&firstSeen, &lastSeen); err != nil {
		t.Fatalf("query stored IP: %v", err)
	}
	if firstSeen != now.Unix() || lastSeen != now.Add(time.Hour).Unix() {
		t.Fatalf("stored times first=%d last=%d, want %d and %d", firstSeen, lastSeen, now.Unix(), now.Add(time.Hour).Unix())
	}

	// A row older than the lookback window is pruned, and the next IP is new.
	old := now.Add(-40 * 24 * time.Hour).Unix()
	if _, err := app.SQL.Exec(`INSERT INTO peer_endpoint_ips (peer_id, ip, first_seen, last_seen) VALUES (2, '198.51.100.1', ?, ?)`, old, old); err != nil {
		t.Fatalf("insert stale row: %v", err)
	}
	isNew, err = app.EndpointIPs.ObserveEndpointIP(2, "198.51.100.2", now.Add(3*time.Hour), lookback)
	if err != nil || !isNew {
		t.Fatalf("IP after stale row: isNew=%v err=%v, want new", isNew, err)
	}
	var staleCount int
	if err := app.SQL.QueryRow(`SELECT COUNT(*) FROM peer_endpoint_ips WHERE peer_id = 2 AND ip = '198.51.100.1'`).Scan(&staleCount); err != nil {
		t.Fatalf("count stale: %v", err)
	}
	if staleCount != 0 {
		t.Fatalf("stale rows = %d, want pruned", staleCount)
	}

	// PruneEndpointIPs removes rows older than the cutoff directly.
	if _, err := app.SQL.Exec(`UPDATE peer_endpoint_ips SET last_seen = ? WHERE peer_id = 2`, now.Add(-31*24*time.Hour).Unix()); err != nil {
		t.Fatalf("age row: %v", err)
	}
	if err := app.EndpointIPs.PruneEndpointIPs(now.Add(-30 * 24 * time.Hour)); err != nil {
		t.Fatalf("PruneEndpointIPs: %v", err)
	}
	var remaining int
	if err := app.SQL.QueryRow(`SELECT COUNT(*) FROM peer_endpoint_ips WHERE peer_id = 2`).Scan(&remaining); err != nil {
		t.Fatalf("count remaining: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("rows remaining = %d, want 0", remaining)
	}

	// Restart with the same database does not make a persisted IP new.
	if err := app.SQL.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	reopened, err := InitDB()
	if err != nil {
		t.Fatalf("reopen InitDB: %v", err)
	}
	defer reopened.SQL.Close()
	isNew, err = reopened.EndpointIPs.ObserveEndpointIP(1, "203.0.113.1", now.Add(4*time.Hour), lookback)
	if err != nil || isNew {
		t.Fatalf("persisted IP after restart: isNew=%v err=%v, want not new", isNew, err)
	}
}
