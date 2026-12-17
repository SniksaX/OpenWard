package db

import (
	"database/sql"
	"errors"
	"time"
)

// EndpointIPsRepo persists the endpoint IPs seen for each peer so a process
// restart does not turn an already known endpoint into a new-IP event.
type EndpointIPsRepo struct {
	db *sql.DB
}

// CreateTable creates the endpoint IP table if it does not exist.
func (r *EndpointIPsRepo) CreateTable() error {
	_, err := r.db.Exec(`
		CREATE TABLE IF NOT EXISTS peer_endpoint_ips (
			peer_id INTEGER NOT NULL,
			ip TEXT NOT NULL,
			first_seen INTEGER NOT NULL,
			last_seen INTEGER NOT NULL,
			PRIMARY KEY (peer_id, ip)
		)
	`)
	return err
}

// PruneEndpointIPs removes rows whose last_seen is older than cutoff.
func (r *EndpointIPsRepo) PruneEndpointIPs(cutoff time.Time) error {
	_, err := r.db.Exec(`DELETE FROM peer_endpoint_ips WHERE last_seen < ?`, cutoff.Unix())
	return err
}

// ObserveEndpointIP records ip for peerID at now and reports whether it is a
// new IP within the lookback window. The first IP ever seen for a peer is
// recorded but not reported as new. Rows older than the window are pruned.
func (r *EndpointIPsRepo) ObserveEndpointIP(peerID int, ip string, now time.Time, lookback time.Duration) (bool, error) {
	nowUnix := now.Unix()
	cutoff := now.Add(-lookback).Unix()
	tx, err := r.db.Begin()
	if err != nil {
		return false, err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var peerRows int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM peer_endpoint_ips WHERE peer_id = ?`, peerID).Scan(&peerRows); err != nil {
		return false, err
	}
	if _, err := tx.Exec(`DELETE FROM peer_endpoint_ips WHERE last_seen < ?`, cutoff); err != nil {
		return false, err
	}
	var lastSeen int64
	err = tx.QueryRow(`SELECT last_seen FROM peer_endpoint_ips WHERE peer_id = ? AND ip = ?`, peerID, ip).Scan(&lastSeen)
	switch {
	case err == nil:
		if _, err := tx.Exec(`UPDATE peer_endpoint_ips SET last_seen = ? WHERE peer_id = ? AND ip = ?`, nowUnix, peerID, ip); err != nil {
			return false, err
		}
		if err := tx.Commit(); err != nil {
			return false, err
		}
		return false, nil
	case errors.Is(err, sql.ErrNoRows):
		if _, err := tx.Exec(`INSERT INTO peer_endpoint_ips (peer_id, ip, first_seen, last_seen) VALUES (?, ?, ?, ?)`, peerID, ip, nowUnix, nowUnix); err != nil {
			return false, err
		}
		if err := tx.Commit(); err != nil {
			return false, err
		}
		return peerRows > 0, nil
	default:
		return false, err
	}
}
