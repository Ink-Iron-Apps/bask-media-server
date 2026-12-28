package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Invite is somebody who has been asked to use this server and has not signed
// in to it yet, with the libraries they will be able to see. No sections means
// all of them, as it does for an account.
type Invite struct {
	Email     string
	Sections  []int64
	CreatedAt time.Time
}

// foldEmail matches the account service's own folding, because the address in
// an assertion is compared with the one typed here.
func foldEmail(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// SaveInvite records what an address will be able to see, replacing an
// earlier invitation to the same one.
func (d *DB) SaveInvite(ctx context.Context, email string, sections []int64) error {
	if sections == nil {
		sections = []int64{}
	}
	encoded, err := json.Marshal(sections)
	if err != nil {
		return fmt.Errorf("save invitation: %w", err)
	}
	_, err = d.sql.ExecContext(ctx,
		`INSERT INTO cloud_invites (email, sections, created_at) VALUES (?, ?, ?)
		 ON CONFLICT(email) DO UPDATE SET sections = excluded.sections, created_at = excluded.created_at`,
		foldEmail(email), string(encoded), millis(time.Now().UTC()))
	if err != nil {
		return fmt.Errorf("save invitation: %w", err)
	}
	return nil
}

// Invites lists the invitations nobody has used yet, newest first.
func (d *DB) Invites(ctx context.Context) ([]Invite, error) {
	rows, err := d.sql.QueryContext(ctx,
		`SELECT email, sections, created_at FROM cloud_invites ORDER BY created_at DESC, email`)
	if err != nil {
		return nil, fmt.Errorf("list invitations: %w", err)
	}
	defer rows.Close()
	var out []Invite
	for rows.Next() {
		var (
			invite   Invite
			sections string
			created  int64
		)
		if err := rows.Scan(&invite.Email, &sections, &created); err != nil {
			return nil, fmt.Errorf("list invitations: %w", err)
		}
		if err := json.Unmarshal([]byte(sections), &invite.Sections); err != nil {
			return nil, fmt.Errorf("read invitation: %w", err)
		}
		invite.CreatedAt = fromMillis(created)
		out = append(out, invite)
	}
	return out, rows.Err()
}

// DeleteInvite withdraws one. Somebody who has the link can still accept it at
// the account service, and arrives here waiting to be allowed.
func (d *DB) DeleteInvite(ctx context.Context, email string) error {
	res, err := d.sql.ExecContext(ctx, `DELETE FROM cloud_invites WHERE email = ?`, foldEmail(email))
	if err != nil {
		return fmt.Errorf("withdraw invitation: %w", err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrNotFound
	}
	return nil
}

// AdmitInvited lets an account in with the libraries its invitation named, and
// reports whether there was an invitation. It is spent by being used.
//
// The caller has verified the address with the account service, which only
// vouches for somebody to this server after they accepted an invitation to it.
func (d *DB) AdmitInvited(ctx context.Context, userID int64, email string) (bool, error) {
	if foldEmail(email) == "" {
		return false, nil
	}
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("admit an invited account: %w", err)
	}
	defer tx.Rollback()

	var encoded string
	err = tx.QueryRowContext(ctx,
		`DELETE FROM cloud_invites WHERE email = ? RETURNING sections`, foldEmail(email)).Scan(&encoded)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("admit an invited account: %w", err)
	}
	var wanted []int64
	if err := json.Unmarshal([]byte(encoded), &wanted); err != nil {
		return false, fmt.Errorf("read invitation: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM user_sections WHERE user_id = ?`, userID); err != nil {
		return false, fmt.Errorf("admit an invited account: %w", err)
	}
	granted := int64(0)
	for _, section := range wanted {
		// Selected rather than inserted outright, because a library can be
		// deleted between the invitation and the day it is used.
		res, err := tx.ExecContext(ctx,
			`INSERT INTO user_sections (user_id, section_id) SELECT ?, id FROM sections WHERE id = ?`, userID, section)
		if err != nil {
			return false, fmt.Errorf("admit an invited account: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return false, fmt.Errorf("admit an invited account: %w", err)
		}
		granted += n
	}
	// No rows means every library, so an invitation whose libraries are all
	// gone must not turn into one for everything. An administrator decides.
	if len(wanted) > 0 && granted == 0 {
		return false, tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET active = 1 WHERE id = ?`, userID); err != nil {
		return false, fmt.Errorf("admit an invited account: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("admit an invited account: %w", err)
	}
	return true, nil
}
