package utils

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	// DefaultTokenTTL is the JWT lifetime when OPENWARD_JWT_TTL is empty or
	// invalid.
	DefaultTokenTTL = 8 * time.Hour
	// MinTokenTTL and MaxTokenTTL bound OPENWARD_JWT_TTL.
	MinTokenTTL = 5 * time.Minute
	MaxTokenTTL = 24 * time.Hour
)

var (
	jwtSecret []byte
	tokenTTL  = DefaultTokenTTL
)

// Claims is the JWT payload. Username and Role are informational for the
// dashboard UI; the server reads both from the database on every request.
// TokenVersion must match users.token_version; a token without it is rejected.
type Claims struct {
	UserID       int    `json:"user_id"`
	Username     string `json:"username"`
	Role         string `json:"role"`
	TokenVersion *int64 `json:"tv,omitempty"`
	jwt.RegisteredClaims
}

func InitSecret() error {
	s := os.Getenv("APP_SECRET")
	if len(s) < 32 {
		return errors.New("APP_SECRET must be set and at least 32 bytes")
	}
	jwtSecret = []byte(s)
	return nil
}

// ParseTokenTTL parses a Go duration between MinTokenTTL and MaxTokenTTL. An
// empty value returns DefaultTokenTTL. An invalid value returns
// DefaultTokenTTL together with an error describing why it was rejected.
func ParseTokenTTL(raw string) (time.Duration, error) {
	if raw == "" {
		return DefaultTokenTTL, nil
	}
	ttl, err := time.ParseDuration(raw)
	if err != nil {
		return DefaultTokenTTL, fmt.Errorf("OPENWARD_JWT_TTL %q is not a duration; using %s", raw, DefaultTokenTTL)
	}
	if ttl < MinTokenTTL || ttl > MaxTokenTTL {
		return DefaultTokenTTL, fmt.Errorf("OPENWARD_JWT_TTL %q is outside %s to %s; using %s", raw, MinTokenTTL, MaxTokenTTL, DefaultTokenTTL)
	}
	return ttl, nil
}

// InitTokenTTL reads OPENWARD_JWT_TTL. The returned error is a warning: the
// lifetime has already fallen back to DefaultTokenTTL.
func InitTokenTTL() (time.Duration, error) {
	ttl, err := ParseTokenTTL(os.Getenv("OPENWARD_JWT_TTL"))
	tokenTTL = ttl
	return ttl, err
}

// TokenTTL returns the configured JWT lifetime.
func TokenTTL() time.Duration {
	return tokenTTL
}

func getSecretKey() []byte {
	if len(jwtSecret) == 0 {
		panic("jwt: InitSecret was never called")
	}
	return jwtSecret
}

func GenerateToken(userID int, username string, role string, tokenVersion int64) (string, error) {
	now := time.Now()
	tv := tokenVersion
	claims := Claims{
		UserID:       userID,
		Username:     username,
		Role:         role,
		TokenVersion: &tv,
		RegisteredClaims: jwt.RegisteredClaims{
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(tokenTTL)),
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(getSecretKey())
}

// ValidateToken checks the signature, algorithm and expiry. It does not check
// the token version or the user; RequireAuth does that against the database.
func ValidateToken(tokenString string) (*Claims, error) {
	claims := &Claims{}
	token, err := jwt.ParseWithClaims(tokenString, claims, func(token *jwt.Token) (interface{}, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
		}
		return getSecretKey(), nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithExpirationRequired())
	if err != nil {
		return nil, err
	}
	if !token.Valid {
		return nil, errors.New("invalid token")
	}
	return claims, nil
}
