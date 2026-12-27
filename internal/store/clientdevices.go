package store

import (
	"context"
	"fmt"
	"time"
)

// maxClientDevices is how many devices an account is remembered to have. Past
// it the one unseen for longest is forgotten: reinstalling a client makes a
// new device, and nobody tidies the old ones up.
const maxClientDevices = 50

// ClientDevice is an install of the client, as it last described itself.
type ClientDevice struct {
	ID       string
	Name     string
	Platform string
	Version  string

	// Updatable is whether it can install a new version by itself.
	Updatable bool

	// Note is what it said about its last attempt, empty when all is well.
	Note string

	// Wanted is the version it has been asked to move to, empty for none.
	Wanted string

	SeenAt time.Time
}

// SeeClientDevice records a device as it describes itself now, and returns the
// version it is being asked to move to. A device that has moved, to that
// version or to a later one, is no longer asked.
func (d *DB) SeeClientDevice(ctx context.Context, userID int64, in ClientDevice) (string, error) {
	var wanted string
	if err := d.sql.QueryRowContext(ctx,
		`INSERT INTO client_devices (user_id, id, name, platform, version, updatable, note, seen_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(user_id, id) DO UPDATE SET
		   name = excluded.name,
		   platform = excluded.platform,
		   version = excluded.version,
		   updatable = excluded.updatable,
		   note = excluded.note,
		   wanted = CASE WHEN excluded.version = version THEN wanted ELSE '' END,
		   seen_at = excluded.seen_at
		 RETURNING wanted`,
		userID, in.ID, in.Name, in.Platform, in.Version, in.Updatable, in.Note,
		millis(time.Now().UTC())).Scan(&wanted); err != nil {
		return "", fmt.Errorf("record device: %w", err)
	}
	if _, err := d.sql.ExecContext(ctx,
		`DELETE FROM client_devices WHERE user_id = ?1 AND id NOT IN (
		   SELECT id FROM client_devices WHERE user_id = ?1 ORDER BY id = ?3 DESC, seen_at DESC LIMIT ?2)`,
		userID, maxClientDevices, in.ID); err != nil {
		return "", fmt.Errorf("forget old devices: %w", err)
	}
	return wanted, nil
}

// ClientDevices lists an account's devices, the most recently seen first.
func (d *DB) ClientDevices(ctx context.Context, userID int64) ([]ClientDevice, error) {
	rows, err := d.sql.QueryContext(ctx,
		`SELECT id, name, platform, version, updatable, note, wanted, seen_at
		   FROM client_devices WHERE user_id = ? ORDER BY seen_at DESC, name`, userID)
	if err != nil {
		return nil, fmt.Errorf("read devices: %w", err)
	}
	defer rows.Close()

	out := []ClientDevice{}
	for rows.Next() {
		var (
			device ClientDevice
			seen   int64
		)
		if err := rows.Scan(&device.ID, &device.Name, &device.Platform, &device.Version,
			&device.Updatable, &device.Note, &device.Wanted, &seen); err != nil {
			return nil, fmt.Errorf("scan device: %w", err)
		}
		device.SeenAt = fromMillis(seen)
		out = append(out, device)
	}
	return out, rows.Err()
}

// WantClientVersion asks every device of an account that can update itself to
// move to a version. Empty withdraws the request.
func (d *DB) WantClientVersion(ctx context.Context, userID int64, version string) error {
	if _, err := d.sql.ExecContext(ctx,
		`UPDATE client_devices SET note = '', wanted = CASE
		   WHEN updatable = 1 AND version <> ?1 THEN ?1 ELSE '' END
		  WHERE user_id = ?2`, version, userID); err != nil {
		return fmt.Errorf("ask devices to update: %w", err)
	}
	return nil
}

// ForgetClientDevice removes a device from the list. It comes back if it is
// used again.
func (d *DB) ForgetClientDevice(ctx context.Context, userID int64, id string) error {
	res, err := d.sql.ExecContext(ctx, `DELETE FROM client_devices WHERE user_id = ? AND id = ?`, userID, id)
	if err != nil {
		return fmt.Errorf("forget device: %w", err)
	}
	if gone, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("forget device: %w", err)
	} else if gone == 0 {
		return ErrNotFound
	}
	return nil
}
