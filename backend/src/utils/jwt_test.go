package utils

import (
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestParseTokenTTL(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		want    time.Duration
		wantErr bool
	}{
		{raw: "", want: 8 * time.Hour},
		{raw: "5m", want: 5 * time.Minute},
		{raw: "1h30m", want: 90 * time.Minute},
		{raw: "24h", want: 24 * time.Hour},
		{raw: "4m59s", want: 8 * time.Hour, wantErr: true},
		{raw: "24h1s", want: 8 * time.Hour, wantErr: true},
		{raw: "-1h", want: 8 * time.Hour, wantErr: true},
		{raw: "0", want: 8 * time.Hour, wantErr: true},
		{raw: "eight hours", want: 8 * time.Hour, wantErr: true},
		{raw: "3600", want: 8 * time.Hour, wantErr: true},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := ParseTokenTTL(tc.raw)
			if got != tc.want {
				t.Fatalf("ttl = %s, want %s", got, tc.want)
			}
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestInitTokenTTLFallsBack(t *testing.T) {
	t.Cleanup(func() { tokenTTL = DefaultTokenTTL })

	t.Setenv("OPENWARD_JWT_TTL", "30m")
	if got, err := InitTokenTTL(); err != nil || got != 30*time.Minute || TokenTTL() != 30*time.Minute {
		t.Fatalf("InitTokenTTL = %s, %v; TokenTTL = %s", got, err, TokenTTL())
	}
	t.Setenv("OPENWARD_JWT_TTL", "48h")
	got, err := InitTokenTTL()
	if err == nil || !strings.Contains(err.Error(), "OPENWARD_JWT_TTL") {
		t.Fatalf("expected a warning naming OPENWARD_JWT_TTL, got %v", err)
	}
	if got != DefaultTokenTTL || TokenTTL() != DefaultTokenTTL {
		t.Fatalf("invalid value must fall back to %s, got %s", DefaultTokenTTL, TokenTTL())
	}
}

func TestGenerateTokenClaims(t *testing.T) {
	t.Setenv("APP_SECRET", strings.Repeat("k", 32))
	if err := InitSecret(); err != nil {
		t.Fatal(err)
	}
	before := time.Now()
	token, err := GenerateToken(7, "alice", "admin", 4)
	if err != nil {
		t.Fatal(err)
	}
	claims, err := ValidateToken(token)
	if err != nil {
		t.Fatalf("ValidateToken: %v", err)
	}
	if claims.UserID != 7 || claims.Username != "alice" || claims.Role != "admin" {
		t.Fatalf("claims = %+v", claims)
	}
	if claims.TokenVersion == nil || *claims.TokenVersion != 4 {
		t.Fatalf("tv = %v, want 4", claims.TokenVersion)
	}
	if claims.ExpiresAt == nil {
		t.Fatal("exp missing")
	}
	exp := claims.ExpiresAt.Time
	if exp.Before(before.Add(DefaultTokenTTL-time.Minute)) || exp.After(time.Now().Add(DefaultTokenTTL+time.Minute)) {
		t.Fatalf("exp = %v, want about now + %s", exp, DefaultTokenTTL)
	}
}

func TestGenerateTokenZeroVersionIsPresent(t *testing.T) {
	t.Setenv("APP_SECRET", strings.Repeat("k", 32))
	if err := InitSecret(); err != nil {
		t.Fatal(err)
	}
	token, err := GenerateToken(1, "a", "admin", 0)
	if err != nil {
		t.Fatal(err)
	}
	claims, err := ValidateToken(token)
	if err != nil {
		t.Fatal(err)
	}
	if claims.TokenVersion == nil || *claims.TokenVersion != 0 {
		t.Fatalf("tv 0 must be encoded, got %v", claims.TokenVersion)
	}
}

func TestValidateTokenRejectsOtherAlgorithms(t *testing.T) {
	secret := strings.Repeat("k", 32)
	t.Setenv("APP_SECRET", secret)
	if err := InitSecret(); err != nil {
		t.Fatal(err)
	}
	tv := int64(0)
	claims := Claims{
		UserID:       1,
		TokenVersion: &tv,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}
	hs512, err := jwt.NewWithClaims(jwt.SigningMethodHS512, claims).SignedString([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateToken(hs512); err == nil {
		t.Fatal("HS512 token must be rejected")
	}
	none, err := jwt.NewWithClaims(jwt.SigningMethodNone, claims).SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateToken(none); err == nil {
		t.Fatal("alg none token must be rejected")
	}
}
