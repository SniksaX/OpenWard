package db

import (
	"bytes"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"openward/src/types"
)

const fakeStoredKey = "FAKE-DEVICE-PRIVATE-KEY-7c1e0b"

func newPurgeDB(t *testing.T) (*AppDB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "purge.db")
	t.Setenv("DB_PATH", path)
	app, err := InitDB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.SQL.Close() })
	if err := app.Users.CreateTable(); err != nil {
		t.Fatal(err)
	}
	if err := app.Peers.CreateTable(); err != nil {
		t.Fatal(err)
	}
	return app, path
}

// storeOldPeers inserts peers the way releases up to 0.8.0 did.
func storeOldPeers(t *testing.T, app *AppDB) {
	t.Helper()
	for i := 0; i < 40; i++ {
		status := "active"
		if i%5 == 0 {
			status = "revoked"
		}
		if err := app.Peers.AddPeer(types.Peer{
			Name: fmt.Sprintf("peer-%d", i), IPAddress: fmt.Sprintf("10.200.200.%d", 200+i),
			PublicKey: fmt.Sprintf("pk-%d", i), Status: status, DeviceType: types.Mobile,
			NetworkRole: types.RoleGuest, LastHandshake: int64(i), TransferRX: 7, TransferTX: 9,
		}); err != nil {
			t.Fatal(err)
		}
	}
	config := "[Interface]\nPrivateKey = " + fakeStoredKey + "\n" + strings.Repeat("# filler\n", 60)
	if _, err := app.SQL.Exec(`UPDATE peers SET client_config = ? WHERE status = 'active'`, config); err != nil {
		t.Fatal(err)
	}
	// An earlier revocation: the value is gone from the row, not from the file.
	if _, err := app.SQL.Exec(`UPDATE peers SET client_config = NULL WHERE id % 3 = 0`); err != nil {
		t.Fatal(err)
	}
}

func dumpPeers(t *testing.T, db *sql.DB) [][]any {
	t.Helper()
	rows, err := db.Query(`SELECT id, user_id, name, ip_address, public_key, status, device_type, network_role,
		last_handshake, transfer_rx, transfer_tx, last_endpoint, allowed_ips, created_at, revoked_at FROM peers ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out [][]any
	for rows.Next() {
		row, targets := make([]any, 15), make([]any, 15)
		for i := range row {
			targets[i] = &row[i]
		}
		if err := rows.Scan(targets...); err != nil {
			t.Fatal(err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func fileHasKey(t *testing.T, path string) bool {
	t.Helper()
	found := false
	for _, name := range []string{path, path + "-wal"} {
		raw, err := os.ReadFile(name)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		found = found || bytes.Contains(raw, []byte(fakeStoredKey))
	}
	return found
}

func countStored(t *testing.T, db *sql.DB) (n int) {
	t.Helper()
	if err := db.QueryRow(`SELECT COUNT(*) FROM peers WHERE client_config IS NOT NULL`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func userVersion(t *testing.T, db *sql.DB) (v int) {
	t.Helper()
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestPurgeClientConfigsErasesKeysAndKeepsPeers(t *testing.T) {
	app, path := newPurgeDB(t)
	storeOldPeers(t, app)
	before := dumpPeers(t, app.SQL)
	if !fileHasKey(t, path) {
		t.Fatal("fixture is wrong: the fake key is not in the database files")
	}

	if err := app.Peers.PurgeClientConfigs(); err != nil {
		t.Fatalf("purge: %v", err)
	}
	if n := countStored(t, app.SQL); n != 0 {
		t.Fatalf("%d configs left", n)
	}
	if fileHasKey(t, path) {
		t.Fatal("the fake key is still in the raw database or WAL bytes")
	}
	if after := dumpPeers(t, app.SQL); !reflect.DeepEqual(before, after) {
		t.Fatalf("other columns changed:\nbefore %v\nafter  %v", before, after)
	}
	if v := userVersion(t, app.SQL); v != 0 {
		t.Fatalf("user_version = %d, want 0", v)
	}

	// A second run has nothing to do and must not write.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	walBefore, _ := os.ReadFile(path + "-wal")
	if err := app.Peers.PurgeClientConfigs(); err != nil {
		t.Fatalf("second purge: %v", err)
	}
	rawAfter, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	walAfter, _ := os.ReadFile(path + "-wal")
	if !bytes.Equal(raw, rawAfter) || !bytes.Equal(walBefore, walAfter) {
		t.Fatal("second purge wrote to the database")
	}
}

// Another process holding a read snapshot blocks the WAL truncation. The purge
// must fail, and the next startup must finish it although the rows are already
// cleared.
func TestPurgeClientConfigsFinishesAfterFailure(t *testing.T) {
	app, path := newPurgeDB(t)
	storeOldPeers(t, app)
	if _, err := app.SQL.Exec(`PRAGMA busy_timeout = 50`); err != nil {
		t.Fatal(err)
	}

	other, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	reader, err := other.Begin()
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := reader.QueryRow(`SELECT COUNT(*) FROM peers`).Scan(&n); err != nil {
		t.Fatal(err)
	}

	err = app.Peers.PurgeClientConfigs()
	if err == nil {
		t.Fatal("purge succeeded although the WAL could not be truncated")
	}
	if strings.Contains(err.Error(), fakeStoredKey) || strings.Contains(err.Error(), "PrivateKey") {
		t.Fatalf("error contains config data: %v", err)
	}
	if !fileHasKey(t, path) {
		t.Fatal("fixture is wrong: the failed purge left no key to clean up")
	}
	if err := reader.Rollback(); err != nil {
		t.Fatal(err)
	}

	if err := app.Peers.PurgeClientConfigs(); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if fileHasKey(t, path) {
		t.Fatal("the retry left the fake key in the database files")
	}
}
