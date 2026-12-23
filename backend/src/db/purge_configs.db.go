package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// purgePending is stored in PRAGMA user_version while a purge is running. The
// rows are cleared before the file is rewritten, so without this mark a purge
// that failed in between would never be finished by the next startup.
const purgePending = 1

// PurgeClientConfigs erases the client configs, private keys included, that
// earlier releases stored in peers.client_config. It also rewrites the database
// file and empties the WAL so the old values do not stay in free pages. It does
// nothing when no config is stored. Errors name the failed step only.
func (p *PeersRepo) PurgeClientConfigs() error {
	ctx := context.Background()
	conn, err := p.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	var stored bool
	if err := conn.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM peers WHERE client_config IS NOT NULL)`).Scan(&stored); err != nil {
		return fmt.Errorf("check stored configs: %w", err)
	}
	var version int
	if err := conn.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("read purge state: %w", err)
	}
	if !stored && version != purgePending {
		return nil
	}

	var secureDelete int
	if err := conn.QueryRowContext(ctx, `PRAGMA secure_delete = ON`).Scan(&secureDelete); err != nil {
		return fmt.Errorf("enable secure_delete: %w", err)
	}
	if secureDelete != 1 {
		return errors.New("enable secure_delete: not supported by this SQLite build")
	}
	if err := clearClientConfigs(ctx, conn); err != nil {
		return fmt.Errorf("clear stored configs: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `VACUUM`); err != nil {
		return fmt.Errorf("vacuum: %w", err)
	}
	var busy, walFrames, checkpointed int
	if err := conn.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &walFrames, &checkpointed); err != nil {
		return fmt.Errorf("wal checkpoint: %w", err)
	}
	if busy != 0 {
		return errors.New("wal checkpoint: the database is in use by another process")
	}
	if _, err := conn.ExecContext(ctx, `PRAGMA user_version = 0`); err != nil {
		return fmt.Errorf("save purge state: %w", err)
	}
	return nil
}

func clearClientConfigs(ctx context.Context, conn *sql.Conn) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, purgePending)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE peers SET client_config = NULL WHERE client_config IS NOT NULL`); err != nil {
		return err
	}
	return tx.Commit()
}
