package types

type UserCred struct {
	ID           int    `json:"id"`
	Username     string `json:"username"`
	Email        string `json:"email"`
	Password     string `json:"-"`
	Role         string `json:"role"`
	TokenVersion int64  `json:"-"`
}

// AuthUser is the identity RequireAuth loads from the database for each
// authenticated request. Username and role always come from here, never from
// the JWT claims.
type AuthUser struct {
	ID           int
	Username     string
	Role         string
	TokenVersion int64
}

type CreateUserCred struct {
	Username string `json:"username"`
	Email    string `json:"email"`
	Password string `json:"password"`
	Role     string `json:"role"`
}

type GetUserCred struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type ClaimRequest struct {
	PeerID   int    `json:"peer_id"`
	Username string `json:"username"`
	Email    string `json:"email"`
	Password string `json:"password"`
}
