package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ErrSubjectTaken is a Bask account that already has an account of its own
// here, one that has been used.
var ErrSubjectTaken = errors.New("that Bask account already has its own account on this server")

// TieCloudSubject makes a Bask account sign in as an account that is already
// here.
//
// Somebody who signed in to Bask before doing this has an empty account
// waiting under their name, and that one is replaced. An account that was
// ever let in, or has anything in it, is not: its history would go with it.
func (d *DB) TieCloudSubject(ctx context.Context, userID int64, subject string) error {
	if subject == "" {
		return errors.New("a cloud account needs a subject")
	}
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("tie cloud account: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var other int64
	var used bool
	err = tx.QueryRowContext(ctx, `
		SELECT id, active OR admin
		    OR EXISTS (SELECT 1 FROM tokens    WHERE user_id = users.id)
		    OR EXISTS (SELECT 1 FROM progress  WHERE user_id = users.id)
		    OR EXISTS (SELECT 1 FROM playlists WHERE user_id = users.id)
		  FROM users WHERE cloud_subject = ? AND id <> ?`, subject, userID).Scan(&other, &used)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return fmt.Errorf("tie cloud account: %w", err)
	case used:
		return ErrSubjectTaken
	default:
		if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, other); err != nil {
			return fmt.Errorf("replace the waiting account: %w", err)
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE users SET cloud_subject = ? WHERE id = ?`, subject, userID)
	if err != nil {
		return fmt.Errorf("tie cloud account: %w", err)
	}
	if err := affected(res, "user"); err != nil {
		return err
	}
	return tx.Commit()
}

// UntieCloudSubject undoes [DB.TieCloudSubject] for one administrator.
func (d *DB) UntieCloudSubject(ctx context.Context, subject string) error {
	_, err := d.sql.ExecContext(ctx, `UPDATE users SET cloud_subject = '' WHERE admin = 1 AND cloud_subject = ? AND cloud_subject <> ''`, subject)
	if err != nil {
		return fmt.Errorf("untie cloud account: %w", err)
	}
	return nil
}

// UntieCloudAdmins stops every Bask account signing in as an administrator.
// Used when a server leaves its account service: whichever one it joins next
// says who a subject is, and it must not find an administrator already waiting
// under an id it can sign for.
func (d *DB) UntieCloudAdmins(ctx context.Context) error {
	if _, err := d.sql.ExecContext(ctx, `UPDATE users SET cloud_subject = '' WHERE admin = 1`); err != nil {
		return fmt.Errorf("untie administrators: %w", err)
	}
	return nil
}
