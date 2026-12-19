package db

import (
	"path/filepath"
	"testing"

	"openward/src/types"
)

func openTestDB(t *testing.T, name string) *AppDB {
	t.Helper()
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), name))
	app, err := InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = app.SQL.Close() })
	return app
}

func TestUsersCreateTableMigratesLegacyDatabase(t *testing.T) {
	app := openTestDB(t, "legacy-users.db")
	// The users schema shipped before token_version existed.
	if _, err := app.SQL.Exec(`
		CREATE TABLE users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username VARCHAR(50) NOT NULL,
			email VARCHAR(255) NOT NULL UNIQUE,
			password_hash VARCHAR(60) NOT NULL,
			role VARCHAR(20) DEFAULT 'standard' NOT NULL
		)
	`); err != nil {
		t.Fatalf("create legacy table: %v", err)
	}
	if _, err := app.SQL.Exec(`INSERT INTO users (username, email, password_hash, role) VALUES ('old', 'old@ow.test', 'h', 'admin')`); err != nil {
		t.Fatalf("insert legacy row: %v", err)
	}

	for i := 0; i < 3; i++ {
		if err := app.Users.CreateTable(); err != nil {
			t.Fatalf("CreateTable run %d: %v", i+1, err)
		}
	}

	exists, err := columnExists(app.SQL, "users", "token_version")
	if err != nil || !exists {
		t.Fatalf("token_version exists=%v err=%v", exists, err)
	}
	var columns int
	if err := app.SQL.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('users') WHERE name = 'token_version'`).Scan(&columns); err != nil {
		t.Fatal(err)
	}
	if columns != 1 {
		t.Fatalf("token_version column count = %d, want 1", columns)
	}
	var notNull int
	var dflt string
	if err := app.SQL.QueryRow(`SELECT "notnull", dflt_value FROM pragma_table_info('users') WHERE name = 'token_version'`).Scan(&notNull, &dflt); err != nil {
		t.Fatal(err)
	}
	if notNull != 1 || dflt != "0" {
		t.Fatalf("token_version notnull=%d default=%q, want 1 and 0", notNull, dflt)
	}

	user, found, err := app.Users.GetAuthUserByID(1)
	if err != nil || !found {
		t.Fatalf("GetAuthUserByID found=%v err=%v", found, err)
	}
	if user.Username != "old" || user.Role != "admin" || user.TokenVersion != 0 {
		t.Fatalf("legacy user = %+v, want old/admin/tv 0", user)
	}
}

func TestUsersCreateTableFreshIsIdempotent(t *testing.T) {
	app := openTestDB(t, "fresh-users.db")
	for i := 0; i < 2; i++ {
		if err := app.Users.CreateTable(); err != nil {
			t.Fatalf("CreateTable run %d: %v", i+1, err)
		}
	}
	exists, err := columnExists(app.SQL, "users", "token_version")
	if err != nil || !exists {
		t.Fatalf("token_version exists=%v err=%v", exists, err)
	}
}

func TestBumpTokenVersionAndLookup(t *testing.T) {
	app := openTestDB(t, "bump.db")
	if err := app.Users.CreateTable(); err != nil {
		t.Fatal(err)
	}
	if err := app.Users.InsertUser(types.UserCred{Username: "alice", Email: "alice@ow.test", Password: "h", Role: "admin"}); err != nil {
		t.Fatal(err)
	}

	for want := int64(1); want <= 2; want++ {
		found, err := app.Users.BumpTokenVersion(1)
		if err != nil || !found {
			t.Fatalf("BumpTokenVersion found=%v err=%v", found, err)
		}
		user, ok, err := app.Users.GetAuthUserByID(1)
		if err != nil || !ok {
			t.Fatalf("GetAuthUserByID ok=%v err=%v", ok, err)
		}
		if user.TokenVersion != want {
			t.Fatalf("tv = %d, want %d", user.TokenVersion, want)
		}
	}

	byEmail, err := app.Users.GetUserByEmail("alice@ow.test")
	if err != nil {
		t.Fatal(err)
	}
	if byEmail.TokenVersion != 2 {
		t.Fatalf("GetUserByEmail tv = %d, want 2", byEmail.TokenVersion)
	}

	found, err := app.Users.BumpTokenVersion(99)
	if err != nil || found {
		t.Fatalf("missing user bump found=%v err=%v, want false nil", found, err)
	}
	if _, ok, err := app.Users.GetAuthUserByID(99); err != nil || ok {
		t.Fatalf("missing user lookup ok=%v err=%v, want false nil", ok, err)
	}
}
