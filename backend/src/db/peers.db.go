package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"openward/src/types"
	"time"
)

// ErrPublicKeyExists is returned when a peers row, revoked rows included,
// already uses the public key.
var ErrPublicKeyExists = errors.New("public_key is already used by another device")

type PeersRepo struct {
	db *sql.DB
}

func (p *PeersRepo) CreateTable() error {
	query1 := `
		CREATE TABLE IF NOT EXISTS peers (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
			name VARCHAR(100) NOT NULL,
			ip_address VARCHAR(39) UNIQUE NOT NULL,
			public_key VARCHAR(44) UNIQUE NOT NULL,
			status VARCHAR(20) DEFAULT 'active',
			device_type VARCHAR(20) DEFAULT 'server',
			network_role VARCHAR(20) DEFAULT 'standard',
			last_handshake BIGINT DEFAULT 0,
			transfer_rx BIGINT DEFAULT 0,
			transfer_tx BIGINT DEFAULT 0,
			client_config TEXT,
			last_endpoint VARCHAR(100) DEFAULT '',
			allowed_ips VARCHAR(100) DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			revoked_at DATETIME
		)
	`
	if _, err := p.db.Exec(query1); err != nil {
		return err
	}

	query2 := `
		CREATE TABLE IF NOT EXISTS peer_events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			public_key VARCHAR(44) NOT NULL,
			action VARCHAR(50) NOT NULL,
			details TEXT,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)
	`
	_, err := p.db.Exec(query2)
	return err
}

func (p *PeersRepo) AddPeer(peer types.Peer) error {
	query := `
		INSERT INTO peers (
			user_id, name, ip_address, public_key, status, device_type,
			network_role, last_handshake, transfer_rx, transfer_tx
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

	_, err := p.db.Exec(query,
		peer.UserID, peer.Name, peer.IPAddress, peer.PublicKey, peer.Status,
		peer.DeviceType, peer.NetworkRole, peer.LastHandshake,
		peer.TransferRX, peer.TransferTX)

	return err
}

func (p *PeersRepo) DeletePeerByPublicKey(publicKey string) error {
	_, err := p.db.Exec(`DELETE FROM peers WHERE public_key = ?`, publicKey)
	return err
}

func roleOctetRange(role types.NetworkRole) (int, int, error) {
	switch role {
	case types.RoleAdmin:
		return 2, 15, nil
	case types.RoleHiddenServer:
		return 16, 49, nil
	case types.RoleSharedServer:
		return 50, 99, nil
	case types.RoleEmployee:
		return 100, 149, nil
	case types.RoleGamer:
		return 150, 199, nil
	case types.RoleGuest:
		return 200, 254, nil
	default:
		return 0, 0, errors.New("invalid network role")
	}
}

func firstFreeIP(start, end int, used map[string]bool, role types.NetworkRole) (string, error) {
	for i := start; i <= end; i++ {
		candidateIP := fmt.Sprintf("10.200.200.%d", i)
		if !used[candidateIP] {
			return candidateIP, nil
		}
	}
	return "", fmt.Errorf("the IP subnet for the role '%s' is completely full", role)
}

func collectUsedIPs(rows *sql.Rows) (map[string]bool, error) {
	usedIPs := make(map[string]bool)
	for rows.Next() {
		var ip string
		if err := rows.Scan(&ip); err != nil {
			return nil, err
		}
		usedIPs[ip] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return usedIPs, nil
}

func (p *PeersRepo) GetAvailableIP(role types.NetworkRole) (string, error) {
	start, end, err := roleOctetRange(role)
	if err != nil {
		return "", err
	}

	query := `SELECT ip_address FROM peers WHERE network_role = ? AND status != 'revoked'`
	rows, err := p.db.Query(query, role)
	if err != nil {
		return "", err
	}
	defer rows.Close()

	usedIPs, err := collectUsedIPs(rows)
	if err != nil {
		return "", err
	}
	return firstFreeIP(start, end, usedIPs, role)
}

// AllocateAndInsertPeer checks that publicKey is unused, picks a free IP and
// inserts the peer in one immediate transaction.
func (p *PeersRepo) AllocateAndInsertPeer(role types.NetworkRole, publicKey string, build func(allocatedIP string) types.Peer) (types.Peer, error) {
	ctx := context.Background()
	conn, err := p.db.Conn(ctx)
	if err != nil {
		return types.Peer{}, err
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return types.Peer{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(ctx, "ROLLBACK")
		}
	}()

	var exists bool
	if err := conn.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM peers WHERE public_key = ?)`, publicKey).Scan(&exists); err != nil {
		return types.Peer{}, err
	}
	if exists {
		return types.Peer{}, ErrPublicKeyExists
	}

	start, end, err := roleOctetRange(role)
	if err != nil {
		return types.Peer{}, err
	}

	rows, err := conn.QueryContext(ctx, `SELECT ip_address FROM peers WHERE network_role = ? AND status != 'revoked'`, role)
	if err != nil {
		return types.Peer{}, err
	}
	usedIPs, err := collectUsedIPs(rows)
	rows.Close()
	if err != nil {
		return types.Peer{}, err
	}

	allocatedIP, err := firstFreeIP(start, end, usedIPs, role)
	if err != nil {
		return types.Peer{}, err
	}

	peer := build(allocatedIP)
	peer.IPAddress = allocatedIP
	peer.PublicKey = publicKey

	_, err = conn.ExecContext(ctx, `
		INSERT INTO peers (
			user_id, name, ip_address, public_key, status, device_type,
			network_role, last_handshake, transfer_rx, transfer_tx
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		peer.UserID, peer.Name, peer.IPAddress, peer.PublicKey, peer.Status,
		peer.DeviceType, peer.NetworkRole, peer.LastHandshake,
		peer.TransferRX, peer.TransferTX)
	if err != nil {
		return types.Peer{}, err
	}

	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return types.Peer{}, err
	}
	committed = true
	return peer, nil
}

func (p *PeersRepo) GetActivePeers() ([]types.Peer, error) {
	query := `SELECT id, name, ip_address, public_key, device_type, network_role, CAST(created_at AS TEXT) FROM peers WHERE status = 'active'`
	rows, err := p.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var peers []types.Peer
	for rows.Next() {
		var peer types.Peer
		var createdAt sql.NullString
		if err := rows.Scan(&peer.ID, &peer.Name, &peer.IPAddress, &peer.PublicKey, &peer.DeviceType, &peer.NetworkRole, &createdAt); err != nil {
			return nil, err
		}
		if createdAt.Valid {
			peer.CreatedAt = parseSQLiteCreatedAt(createdAt.String)
		}
		peers = append(peers, peer)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate active peers: %w", err)
	}
	return peers, nil
}

// parseSQLiteCreatedAt parses the text form of a SQLite created_at value. A
// missing or unparsable value returns the zero time so callers can omit it.
func parseSQLiteCreatedAt(value string) time.Time {
	layouts := []string{
		"2006-01-02 15:04:05",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02T15:04:05Z07:00",
		"2006-01-02 15:04:05-07:00",
		time.RFC3339Nano,
	}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UTC()
		}
	}
	return time.Time{}
}

func (p *PeersRepo) GetPeersByUserID(userID int) ([]types.Peer, error) {
	query := `SELECT id, user_id, name, ip_address, public_key, status, device_type, network_role 
	          FROM peers WHERE user_id = ? ORDER BY created_at DESC`

	rows, err := p.db.Query(query, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var peers []types.Peer
	for rows.Next() {
		var peer types.Peer
		if err := rows.Scan(&peer.ID, &peer.UserID, &peer.Name, &peer.IPAddress, &peer.PublicKey, &peer.Status, &peer.DeviceType, &peer.NetworkRole); err != nil {
			return nil, err
		}
		peers = append(peers, peer)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate peers for user %d: %w", userID, err)
	}
	return peers, nil
}

func (p *PeersRepo) RevokePeer(publicKey string) error {
	var id int
	var ip string

	queryGet := `SELECT id, ip_address FROM peers WHERE public_key = ? LIMIT 1`
	err := p.db.QueryRow(queryGet, publicKey).Scan(&id, &ip)
	if err != nil {
		return fmt.Errorf("failed to find peer to revoke: %v", err)
	}

	releasedIP := fmt.Sprintf("%s-rev-%d", ip, id)

	queryUpdate := `UPDATE peers SET status = 'revoked', ip_address = ?, revoked_at = CURRENT_TIMESTAMP, client_config = NULL WHERE id = ? AND status != 'revoked'`
	res, err := p.db.Exec(queryUpdate, releasedIP, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errors.New("peer is already revoked")
	}
	return nil
}

func (p *PeersRepo) GetAllPeers() ([]types.Peer, error) {
	query := `SELECT id, user_id, name, ip_address, public_key, status, device_type, network_role, created_at 
	          FROM peers ORDER BY created_at DESC`

	rows, err := p.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var peers []types.Peer
	for rows.Next() {
		var peer types.Peer
		if err := rows.Scan(&peer.ID, &peer.UserID, &peer.Name, &peer.IPAddress, &peer.PublicKey, &peer.Status, &peer.DeviceType, &peer.NetworkRole, &peer.CreatedAt); err != nil {
			return nil, err
		}
		peers = append(peers, peer)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate peers: %w", err)
	}
	return peers, nil
}

func (p *PeersRepo) GetPeerByIP(ip string) (*types.PeerClaim, error) {
	query := `SELECT id, user_id, ip_address FROM peers WHERE ip_address = ? AND status = 'active' LIMIT 1`

	var claim types.PeerClaim
	var userID sql.NullInt64

	err := p.db.QueryRow(query, ip).Scan(&claim.ID, &userID, &claim.IPAddress)
	if err != nil {
		return nil, err
	}

	if userID.Valid {
		v := int(userID.Int64)
		claim.UserID = &v
	}

	return &claim, nil
}

func (p *PeersRepo) ClaimPeer(tx *sql.Tx, peerID, userID int) error {
	query := `UPDATE peers SET user_id = ? WHERE id = ? AND user_id IS NULL`
	res, err := tx.Exec(query, userID, peerID)
	if err != nil {
		return err
	}
	rows, _ := res.RowsAffected()
	if rows == 0 {
		return errors.New("peer is already claimed or does not exist")
	}
	return nil
}

func (p *PeersRepo) GetPeerConfig(publicKey string) (string, error) {
	query := `SELECT client_config FROM peers WHERE public_key = ?`

	var config sql.NullString

	err := p.db.QueryRow(query, publicKey).Scan(&config)
	if err != nil {
		return "", err
	}

	return config.String, nil
}

func (p *PeersRepo) GetPeerStatus(publicKey string) (string, error) {
	var status string
	if err := p.db.QueryRow(`SELECT status FROM peers WHERE public_key = ? LIMIT 1`, publicKey).Scan(&status); err != nil {
		return "", err
	}
	return status, nil
}

func (p *PeersRepo) AddPeerEvent(publicKey, action, details string) error {
	_, err := p.db.Exec(
		`INSERT INTO peer_events (public_key, action, details) VALUES (?, ?, ?)`,
		publicKey, action, details,
	)
	return err
}
