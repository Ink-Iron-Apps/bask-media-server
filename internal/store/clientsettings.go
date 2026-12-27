package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Bounds on what an account may keep here. Generous for settings, and small
// enough that this is not somewhere to put anything else.
const (
	MaxClientSettings     = 500
	MaxClientSettingKey   = 200
	MaxClientSettingValue = 64 << 10
)

// ErrTooManySettings is an account that has filled its share.
var ErrTooManySettings = errors.New("too many settings")

// ClientSettings is everything an account's devices have shared, by key.
func (d *DB) ClientSettings(ctx context.Context, userID int64) (map[string]json.RawMessage, error) {
	rows, err := d.sql.QueryContext(ctx, `SELECT key, value FROM client_settings WHERE user_id = ?`, userID)
	if err != nil {
		return nil, fmt.Errorf("read client settings: %w", err)
	}
	defer rows.Close()

	out := make(map[string]json.RawMessage)
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, fmt.Errorf("scan client setting: %w", err)
		}
		out[key] = json.RawMessage(value)
	}
	return out, rows.Err()
}

// SaveClientSettings records the settings given and leaves every other one as
// it was.
func (d *DB) SaveClientSettings(ctx context.Context, userID int64, changes map[string]json.RawMessage) error {
	if len(changes) == 0 {
		return nil
	}
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("save client settings: %w", err)
	}
	defer tx.Rollback()

	now := millis(time.Now().UTC())
	for key, value := range changes {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO client_settings (user_id, key, value, updated_at) VALUES (?, ?, ?, ?)
			 ON CONFLICT(user_id, key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
			userID, key, string(value), now); err != nil {
			return fmt.Errorf("save client setting: %w", err)
		}
	}
	var count int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM client_settings WHERE user_id = ?`, userID).Scan(&count); err != nil {
		return fmt.Errorf("count client settings: %w", err)
	}
	if count > MaxClientSettings {
		return ErrTooManySettings
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("save client settings: %w", err)
	}
	return nil
}
