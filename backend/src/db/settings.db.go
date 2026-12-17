package db

import (
	"database/sql"
	"errors"
	"time"
)

// Setting is one effective stored setting row.
type Setting struct {
	Key       string
	Value     string
	UpdatedAt int64
	UpdatedBy string
}

// SettingEvent is one audit row for a successful settings change.
type SettingEvent struct {
	ID       int64
	Key      string
	OldValue *string
	NewValue *string
	Actor    string
	At       int64
}

// SettingsRepo stores UI-editable settings and their audit rows.
type SettingsRepo struct {
	db *sql.DB
}

// CreateTable creates the settings and audit tables if they do not exist.
func (r *SettingsRepo) CreateTable() error {
	if _, err := r.db.Exec(`
		CREATE TABLE IF NOT EXISTS settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at INTEGER NOT NULL,
			updated_by TEXT NOT NULL
		)
	`); err != nil {
		return err
	}
	_, err := r.db.Exec(`
		CREATE TABLE IF NOT EXISTS settings_events (
			id INTEGER PRIMARY KEY,
			key TEXT NOT NULL,
			old_value TEXT,
			new_value TEXT,
			actor TEXT NOT NULL,
			at INTEGER NOT NULL
		)
	`)
	return err
}

// Get returns one stored setting and whether it exists.
func (r *SettingsRepo) Get(key string) (Setting, bool, error) {
	var setting Setting
	err := r.db.QueryRow(`SELECT key, value, updated_at, updated_by FROM settings WHERE key = ?`, key).
		Scan(&setting.Key, &setting.Value, &setting.UpdatedAt, &setting.UpdatedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return Setting{}, false, nil
	}
	if err != nil {
		return Setting{}, false, err
	}
	return setting, true, nil
}

// List returns every stored setting ordered by key.
func (r *SettingsRepo) List() ([]Setting, error) {
	rows, err := r.db.Query(`SELECT key, value, updated_at, updated_by FROM settings ORDER BY key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	settings := make([]Setting, 0)
	for rows.Next() {
		var setting Setting
		if err := rows.Scan(&setting.Key, &setting.Value, &setting.UpdatedAt, &setting.UpdatedBy); err != nil {
			return nil, err
		}
		settings = append(settings, setting)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return settings, nil
}

// Upsert stores value for key and writes exactly one audit event in the same
// transaction. The returned pointer is nil when the key had no previous row.
func (r *SettingsRepo) Upsert(key, value, actor string, at time.Time) (*string, error) {
	tx, err := r.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var previous sql.NullString
	err = tx.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&previous)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	var oldValue *string
	if err == nil && previous.Valid {
		valueCopy := previous.String
		oldValue = &valueCopy
	}
	if _, err := tx.Exec(`
		INSERT INTO settings (key, value, updated_at, updated_by) VALUES (?, ?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at, updated_by = excluded.updated_by
	`, key, value, at.Unix(), actor); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO settings_events (key, old_value, new_value, actor, at) VALUES (?, ?, ?, ?, ?)`,
		key, oldValue, value, actor, at.Unix()); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return oldValue, nil
}

// RecentEvents returns the newest settings audit rows first.
func (r *SettingsRepo) RecentEvents(limit int) ([]SettingEvent, error) {
	if limit <= 0 {
		return []SettingEvent{}, nil
	}
	rows, err := r.db.Query(`SELECT id, key, old_value, new_value, actor, at FROM settings_events ORDER BY at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := make([]SettingEvent, 0)
	for rows.Next() {
		var event SettingEvent
		var oldValue, newValue sql.NullString
		if err := rows.Scan(&event.ID, &event.Key, &oldValue, &newValue, &event.Actor, &event.At); err != nil {
			return nil, err
		}
		if oldValue.Valid {
			value := oldValue.String
			event.OldValue = &value
		}
		if newValue.Valid {
			value := newValue.String
			event.NewValue = &value
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return events, nil
}
