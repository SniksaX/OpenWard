package services

import (
	"database/sql"
	"errors"

	"golang.org/x/crypto/bcrypt"

	"openward/src/db"
	"openward/src/types"
	"openward/src/utils"
)

func CreateUser(req types.CreateUserCred, userRepo *db.UsersRepo) error {
	if req.Email == "" {
		return errors.New("email cannot be empty")
	}
	if req.Username == "" {
		return errors.New("username cannot be empty")
	}
	if req.Password == "" {
		return errors.New("password cannot be empty")
	}

	hashedBytes, err := bcrypt.GenerateFromPassword([]byte(req.Password), passwordHashCost)
	if err != nil {
		return errors.New("failed to hash password")
	}

	role := req.Role
	if role == "" {
		role = "standard"
	}

	newUser := types.UserCred{
		Username: req.Username,
		Email:    req.Email,
		Password: string(hashedBytes),
		Role:     role,
	}

	err = userRepo.InsertUser(newUser)
	if err != nil {
		return errors.New("user with this email already exists")
	}

	return nil
}

// passwordHashCost is the bcrypt cost for stored password hashes and for the
// dummy hash compared on the unknown-email login path.
const passwordHashCost = bcrypt.DefaultCost

var (
	// ErrInvalidCredentials is the only authentication failure a login caller
	// sees, whether the email is unknown or the password is wrong.
	ErrInvalidCredentials = errors.New("invalid email or password")
	// ErrLoginUnavailable means the login could not be completed for a server
	// side reason (database or token signing failure).
	ErrLoginUnavailable = errors.New("login unavailable")

	// comparePassword is bcrypt.CompareHashAndPassword. Tests replace it to
	// observe which hash the failure path compares against.
	comparePassword = bcrypt.CompareHashAndPassword

	// dummyPasswordHash is compared when the email does not exist so an
	// unknown email costs the same bcrypt work as a wrong password.
	dummyPasswordHash []byte
)

func init() {
	hash, err := bcrypt.GenerateFromPassword([]byte("openward-unknown-user-placeholder"), passwordHashCost)
	if err != nil {
		panic("services: cannot generate the dummy password hash: " + err.Error())
	}
	dummyPasswordHash = hash
}

func AuthenticateUser(req types.GetUserCred, userRepo *db.UsersRepo) (string, error) {
	if req.Email == "" || req.Password == "" {
		return "", ErrInvalidCredentials
	}

	user, err := userRepo.GetUserByEmail(req.Email)
	if errors.Is(err, sql.ErrNoRows) {
		_ = comparePassword(dummyPasswordHash, []byte(req.Password))
		return "", ErrInvalidCredentials
	}
	if err != nil {
		return "", ErrLoginUnavailable
	}

	if err := comparePassword([]byte(user.Password), []byte(req.Password)); err != nil {
		return "", ErrInvalidCredentials
	}

	token, err := utils.GenerateToken(user.ID, user.Username, user.Role, user.TokenVersion)
	if err != nil {
		return "", ErrLoginUnavailable
	}

	return token, nil
}

func ClaimAccount(req types.ClaimRequest, callerIP string, userRepo *db.UsersRepo, peersRepo *db.PeersRepo, dbConn *sql.DB) (string, error) {
	peer, err := peersRepo.GetPeerByIP(callerIP)
	if err != nil {
		return "", errors.New("no active peer found for your IP address")
	}

	if peer.ID != req.PeerID {
		return "", errors.New("peer_id does not match your WireGuard IP — claim rejected")
	}

	if peer.UserID != nil {
		return "", errors.New("this peer has already been claimed")
	}

	if req.Username == "" || req.Email == "" || req.Password == "" {
		return "", errors.New("username, email, and password are required")
	}

	hashedBytes, err := bcrypt.GenerateFromPassword([]byte(req.Password), passwordHashCost)
	if err != nil {
		return "", errors.New("failed to hash password")
	}

	newUser := types.UserCred{
		Username: req.Username,
		Email:    req.Email,
		Password: string(hashedBytes),
		Role:     "standard",
	}

	tx, err := dbConn.Begin()
	if err != nil {
		return "", errors.New("failed to begin transaction")
	}
	defer tx.Rollback()

	newUserID, err := userRepo.InsertUserTx(tx, newUser)
	if err != nil {
		return "", errors.New("a user with that email already exists")
	}

	if err := peersRepo.ClaimPeer(tx, req.PeerID, newUserID); err != nil {
		return "", err
	}

	if err := tx.Commit(); err != nil {
		return "", errors.New("failed to commit claim transaction")
	}

	token, err := utils.GenerateToken(newUserID, req.Username, "standard", 0)
	if err != nil {
		return "", errors.New("failed to generate token")
	}

	return token, nil
}

// RevokeUserTokens invalidates every JWT already issued to the user by bumping
// users.token_version. A user that no longer exists has no valid token left,
// so that case is not an error.
func RevokeUserTokens(userID int, userRepo *db.UsersRepo) error {
	if _, err := userRepo.BumpTokenVersion(userID); err != nil {
		return errors.New("failed to revoke tokens")
	}
	return nil
}
