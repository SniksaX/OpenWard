package services

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"openward/src/db"
	"openward/src/types"
	"openward/src/utils"
)

type compareCall struct {
	hash     []byte
	password string
}

// recordCompares swaps comparePassword for a recorder that still runs the
// real bcrypt comparison.
func recordCompares(t *testing.T) *[]compareCall {
	t.Helper()
	var calls []compareCall
	original := comparePassword
	comparePassword = func(hash, password []byte) error {
		calls = append(calls, compareCall{hash: append([]byte(nil), hash...), password: string(password)})
		return original(hash, password)
	}
	t.Cleanup(func() { comparePassword = original })
	return &calls
}

func newAuthenticateDB(t *testing.T) *db.AppDB {
	t.Helper()
	t.Setenv("APP_SECRET", strings.Repeat("a", 40))
	if err := utils.InitSecret(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "authenticate.db"))
	app, err := db.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = app.SQL.Close() })
	if err := app.Users.CreateTable(); err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("right password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Users.InsertUser(types.UserCred{Username: "alice", Email: "alice@ow.test", Password: string(hash), Role: "admin"}); err != nil {
		t.Fatal(err)
	}
	return app
}

func TestDummyHashUsesStoredHashCost(t *testing.T) {
	cost, err := bcrypt.Cost(dummyPasswordHash)
	if err != nil {
		t.Fatalf("dummy hash is not a bcrypt hash: %v", err)
	}
	if cost != passwordHashCost || passwordHashCost != bcrypt.DefaultCost {
		t.Fatalf("dummy cost = %d, passwordHashCost = %d, want %d", cost, passwordHashCost, bcrypt.DefaultCost)
	}
}

func TestAuthenticateUnknownEmailComparesDummyHash(t *testing.T) {
	app := newAuthenticateDB(t)
	calls := recordCompares(t)

	_, err := AuthenticateUser(types.GetUserCred{Email: "nobody@ow.test", Password: "guess"}, app.Users)
	if !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("err = %v, want ErrInvalidCredentials", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("compare calls = %d, want exactly 1", len(*calls))
	}
	if !bytes.Equal((*calls)[0].hash, dummyPasswordHash) || (*calls)[0].password != "guess" {
		t.Fatalf("unknown email compared %q against %q, want the dummy hash", (*calls)[0].password, (*calls)[0].hash)
	}
}

func TestAuthenticateWrongPasswordComparesUserHash(t *testing.T) {
	app := newAuthenticateDB(t)
	calls := recordCompares(t)

	_, err := AuthenticateUser(types.GetUserCred{Email: "alice@ow.test", Password: "wrong"}, app.Users)
	if !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("err = %v, want ErrInvalidCredentials", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("compare calls = %d, want exactly 1", len(*calls))
	}
	if bytes.Equal((*calls)[0].hash, dummyPasswordHash) {
		t.Fatal("existing user compared against the dummy hash")
	}
}

func TestAuthenticateSuccess(t *testing.T) {
	app := newAuthenticateDB(t)
	calls := recordCompares(t)

	token, err := AuthenticateUser(types.GetUserCred{Email: "alice@ow.test", Password: "right password"}, app.Users)
	if err != nil || token == "" {
		t.Fatalf("token=%q err=%v", token, err)
	}
	if len(*calls) != 1 {
		t.Fatalf("compare calls = %d, want 1", len(*calls))
	}
}

func TestAuthenticateEmptyFields(t *testing.T) {
	app := newAuthenticateDB(t)
	for _, req := range []types.GetUserCred{
		{Email: "", Password: "x"},
		{Email: "alice@ow.test", Password: ""},
	} {
		if _, err := AuthenticateUser(req, app.Users); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("AuthenticateUser(%+v) err = %v, want ErrInvalidCredentials", req, err)
		}
	}
}

func TestAuthenticateDatabaseErrorIsNotInvalidCredentials(t *testing.T) {
	app := newAuthenticateDB(t)
	calls := recordCompares(t)
	if err := app.SQL.Close(); err != nil {
		t.Fatal(err)
	}
	_, err := AuthenticateUser(types.GetUserCred{Email: "alice@ow.test", Password: "x"}, app.Users)
	if !errors.Is(err, ErrLoginUnavailable) {
		t.Fatalf("err = %v, want ErrLoginUnavailable", err)
	}
	if len(*calls) != 0 {
		t.Fatalf("compare calls = %d, want 0 on a database error", len(*calls))
	}
}
