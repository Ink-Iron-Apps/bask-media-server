package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Probe is what was read out of a file the last time it was opened, or nil
// where the file has not been read, or has changed since.
//
// The answer is the reader's own, stored as it was given: this package has no
// opinion about what is inside a media file.
func (d *DB) Probe(ctx context.Context, path string, size int64, modified time.Time, version int) ([]byte, error) {
	var answer []byte
	err := d.sql.QueryRowContext(ctx,
		`SELECT answer FROM probes WHERE path = ? AND size = ? AND modified_at = ? AND version = ?`,
		path, size, millis(modified), version).Scan(&answer)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read probe: %w", err)
	}
	return answer, nil
}

// SaveProbe remembers what was read out of a file, for as long as the file
// keeps this size and this date.
func (d *DB) SaveProbe(ctx context.Context, path string, size int64, modified time.Time, version int, answer []byte) error {
	if _, err := d.sql.ExecContext(ctx,
		`INSERT INTO probes (path, size, modified_at, version, answer) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(path) DO UPDATE SET size = excluded.size, modified_at = excluded.modified_at,
		   version = excluded.version, answer = excluded.answer`,
		path, size, millis(modified), version, answer); err != nil {
		return fmt.Errorf("save probe: %w", err)
	}
	return nil
}

// ForgetProbes drops what is remembered about files no library holds.
func (d *DB) ForgetProbes(ctx context.Context) error {
	if _, err := d.sql.ExecContext(ctx,
		`DELETE FROM probes WHERE NOT EXISTS (SELECT 1 FROM parts WHERE parts.path = probes.path)`); err != nil {
		return fmt.Errorf("forget probes: %w", err)
	}
	return nil
}
