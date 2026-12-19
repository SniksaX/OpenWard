package db

import (
	"database/sql"
	"errors"
	"openward/src/types"
)

type UsersRepo struct {
	db *sql.DB
}

func (u *UsersRepo) CreateTable() error {
	query := `
		CREATE TABLE IF NOT EXISTS users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username VARCHAR(50) NOT NULL,
			email VARCHAR(255) NOT NULL UNIQUE,
			password_hash VARCHAR(60) NOT NULL,
			role VARCHAR(20) DEFAULT 'standard' NOT NULL,
			token_version INTEGER NOT NULL DEFAULT 0
		)
	`
	if _, err := u.db.Exec(query); err != nil {
		return err
	}
	return u.ensureTokenVersionColumn()
}

// ensureTokenVersionColumn adds users.token_version to a database created
// before the column existed. It is a no-op when the column is present.
func (u *UsersRepo) ensureTokenVersionColumn() error {
	exists, err := columnExists(u.db, "users", "token_version")
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	_, err = u.db.Exec(`ALTER TABLE users ADD COLUMN token_version INTEGER NOT NULL DEFAULT 0`)
	return err
}

func columnExists(conn *sql.DB, table, column string) (bool, error) {
	rows, err := conn.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	found := false
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return false, err
		}
		if name == column {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return found, nil
}

func (u *UsersRepo) InsertUser(req types.UserCred) error {
	query := `INSERT INTO users (username, email, password_hash, role) VALUES (?, ?, ?, ?)`
	_, err := u.db.Exec(query, req.Username, req.Email, req.Password, req.Role)
	return err
}

func (u *UsersRepo) GetUserByEmail(email string) (*types.UserCred, error) {
	query := `SELECT id, username, email, password_hash, role, token_version FROM users WHERE email = ?`

	var user types.UserCred
	err := u.db.QueryRow(query, email).Scan(&user.ID, &user.Username, &user.Email, &user.Password, &user.Role, &user.TokenVersion)
	if err != nil {
		return nil, err
	}

	return &user, nil
}

// GetAuthUserByID returns the identity used to authorize a request and whether
// the user exists.
func (u *UsersRepo) GetAuthUserByID(id int) (types.AuthUser, bool, error) {
	var user types.AuthUser
	err := u.db.QueryRow(`SELECT id, username, role, token_version FROM users WHERE id = ?`, id).
		Scan(&user.ID, &user.Username, &user.Role, &user.TokenVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return types.AuthUser{}, false, nil
	}
	if err != nil {
		return types.AuthUser{}, false, err
	}
	return user, true, nil
}

// BumpTokenVersion increments users.token_version so every JWT issued before
// the call is rejected. It reports whether the user exists.
func (u *UsersRepo) BumpTokenVersion(id int) (bool, error) {
	res, err := u.db.Exec(`UPDATE users SET token_version = token_version + 1 WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (u *UsersRepo) GetAllUsers() ([]types.UserCred, error) {
	query := `SELECT id, username, email, role FROM users`

	rows, err := u.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var users []types.UserCred
	for rows.Next() {
		var user types.UserCred
		if err := rows.Scan(&user.ID, &user.Username, &user.Email, &user.Role); err != nil {
			return nil, err
		}
		users = append(users, user)
	}

	if err = rows.Err(); err != nil {
		return nil, err
	}

	if users == nil {
		users = []types.UserCred{}
	}

	return users, nil
}

func (u *UsersRepo) InsertUserTx(tx *sql.Tx, req types.UserCred) (int, error) {
	query := `INSERT INTO users (username, email, password_hash, role) VALUES (?, ?, ?, ?)`
	res, err := tx.Exec(query, req.Username, req.Email, req.Password, req.Role)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	return int(id), err
}
