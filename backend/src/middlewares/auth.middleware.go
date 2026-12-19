package middlewares

import (
	"context"
	"log"
	"net/http"
	"strings"

	"openward/src/metrics"
	"openward/src/types"
	"openward/src/utils"
)

type ctxKey string

const (
	CtxUserID   ctxKey = "user_id"
	CtxUsername ctxKey = "username"
	CtxRole     ctxKey = "role"
)

// AuthUserStore loads the user a JWT refers to. *db.UsersRepo implements it.
type AuthUserStore interface {
	GetAuthUserByID(id int) (types.AuthUser, bool, error)
}

// bearerToken returns the token from an "Authorization: Bearer <token>"
// header. The scheme is case-insensitive and any run of whitespace separates
// it from the token. Anything other than exactly two fields returns "".
func bearerToken(header string) string {
	parts := strings.Fields(header)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return parts[1]
}

func RequireAuth(users AuthUserStore, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tokenString := bearerToken(r.Header.Get("Authorization"))
		if tokenString == "" {
			metrics.RecordDenied(metrics.DeniedUnauthorized)
			utils.WriteError(w, http.StatusUnauthorized, "Authentication required")
			return
		}

		claims, err := utils.ValidateToken(tokenString)
		if err != nil || claims.TokenVersion == nil {
			metrics.RecordDenied(metrics.DeniedUnauthorized)
			utils.WriteError(w, http.StatusUnauthorized, "Invalid or expired token")
			return
		}

		user, found, err := users.GetAuthUserByID(claims.UserID)
		if err != nil {
			log.Printf("auth: user lookup failed: %v", err)
			utils.WriteError(w, http.StatusInternalServerError, "internal server error")
			return
		}
		if !found || user.TokenVersion != *claims.TokenVersion {
			metrics.RecordDenied(metrics.DeniedUnauthorized)
			utils.WriteError(w, http.StatusUnauthorized, "Invalid or expired token")
			return
		}

		ctx := context.WithValue(r.Context(), CtxUserID, user.ID)
		ctx = context.WithValue(ctx, CtxUsername, user.Username)
		ctx = context.WithValue(ctx, CtxRole, user.Role)

		next.ServeHTTP(w, r.WithContext(ctx))
	}
}

func RequireRole(role string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got, ok := r.Context().Value(CtxRole).(string)
		if !ok || got != role {
			metrics.RecordDenied(metrics.DeniedForbidden)
			utils.WriteError(w, http.StatusForbidden, "Insufficient role")
			return
		}
		next.ServeHTTP(w, r)
	}
}
