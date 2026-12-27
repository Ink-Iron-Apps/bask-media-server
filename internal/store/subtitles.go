package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/inknironapps/bask-media-server/internal/domain"
)

// ReplaceSubtitles rewrites what is known about one file's subtitles.
//
// Wholesale rather than merged, for the same reason the markers are: a scan
// is the authority on what is there now, and a sidecar somebody deleted has
// to stop being offered.
func (d *DB) ReplaceSubtitles(ctx context.Context, itemID, partID int64, found []domain.Subtitle) error {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("replace subtitles: %w", err)
	}
	defer tx.Rollback()

	if err := replaceSubtitlesTx(ctx, tx, itemID, partID, found); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("replace subtitles: %w", err)
	}
	return nil
}

func replaceSubtitlesTx(ctx context.Context, tx *sql.Tx, itemID, partID int64, found []domain.Subtitle) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM subtitles WHERE part_id = ?`, partID); err != nil {
		return fmt.Errorf("clear subtitles: %w", err)
	}
	for _, sub := range found {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO subtitles
			   (item_id, part_id, external, stream_index, path, codec, language, title, forced, is_default, hearing)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			itemID, partID, sub.External, sub.StreamIndex, sub.Path, sub.Codec,
			sub.Language, sub.Title, sub.Forced, sub.Default, sub.Hearing); err != nil {
			return fmt.Errorf("write subtitle: %w", err)
		}
	}
	return nil
}

// AddSubtitle records one subtitle beside what is already known, rather than
// replacing the lot.
//
// For a subtitle that was fetched rather than scanned: the scan is still the
// authority on what is on disk, and this writes a file that is now on disk,
// so the next scan finds the same thing and leaves the row alone. Idempotent
// on the identity index, so fetching the same subtitle twice is one row.
func (d *DB) AddSubtitle(ctx context.Context, itemID, partID int64, sub domain.Subtitle) (*domain.Subtitle, error) {
	if _, err := d.sql.ExecContext(ctx,
		`INSERT INTO subtitles
		   (item_id, part_id, external, stream_index, path, codec, language, title, forced, is_default, hearing)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(part_id, external, stream_index, path) DO UPDATE SET
		   codec = excluded.codec,
		   language = excluded.language,
		   title = excluded.title,
		   forced = excluded.forced,
		   hearing = excluded.hearing`,
		itemID, partID, sub.External, sub.StreamIndex, sub.Path, sub.Codec,
		sub.Language, sub.Title, sub.Forced, sub.Default, sub.Hearing); err != nil {
		return nil, fmt.Errorf("add subtitle: %w", err)
	}

	var id int64
	if err := d.sql.QueryRowContext(ctx,
		`SELECT id FROM subtitles WHERE part_id = ? AND external = ? AND stream_index = ? AND path = ?`,
		partID, sub.External, sub.StreamIndex, sub.Path).Scan(&id); err != nil {
		return nil, fmt.Errorf("add subtitle: %w", err)
	}
	return d.Subtitle(ctx, id)
}

const subtitleColumns = `id, item_id, part_id, external, stream_index, path, codec, language, title, forced, is_default, hearing`

func scanSubtitle(row interface{ Scan(...any) error }) (domain.Subtitle, error) {
	var sub domain.Subtitle
	err := row.Scan(&sub.ID, &sub.ItemID, &sub.PartID, &sub.External, &sub.StreamIndex,
		&sub.Path, &sub.Codec, &sub.Language, &sub.Title, &sub.Forced, &sub.Default, &sub.Hearing)
	return sub, err
}

// Subtitles reads the subtitles for a set of items in one query, which is
// what keeps drawing a season's episodes two queries rather than two per row.
//
// Ordered so a client that takes the first of a language gets the useful one:
// the default track, then forced, then whatever was found first.
func (d *DB) Subtitles(ctx context.Context, itemIDs []int64) (map[int64][]domain.Subtitle, error) {
	if len(itemIDs) == 0 {
		return nil, nil
	}
	clause, args := inClause(itemIDs)
	only, scope := d.only("items.section_id")
	rows, err := d.sql.QueryContext(ctx,
		`SELECT `+prefixed("subtitles", subtitleColumns)+`
		   FROM subtitles JOIN items ON items.id = subtitles.item_id
		  WHERE subtitles.item_id IN (`+clause+`)`+only+`
		  ORDER BY subtitles.item_id, subtitles.is_default DESC, subtitles.forced DESC,
		           subtitles.external, subtitles.id`, append(args, scope...)...)
	if err != nil {
		return nil, fmt.Errorf("read subtitles: %w", err)
	}
	defer rows.Close()

	out := make(map[int64][]domain.Subtitle, len(itemIDs))
	for rows.Next() {
		sub, err := scanSubtitle(rows)
		if err != nil {
			return nil, fmt.Errorf("scan subtitle: %w", err)
		}
		out[sub.ItemID] = append(out[sub.ItemID], sub)
	}
	return out, rows.Err()
}

// Subtitle reads one, which is what a request for the text itself needs.
func (d *DB) Subtitle(ctx context.Context, id int64) (*domain.Subtitle, error) {
	only, scope := d.only("items.section_id")
	sub, err := scanSubtitle(d.sql.QueryRowContext(ctx,
		`SELECT `+prefixed("subtitles", subtitleColumns)+`
		   FROM subtitles JOIN items ON items.id = subtitles.item_id
		  WHERE subtitles.id = ?`+only, append([]any{id}, scope...)...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read subtitle: %w", err)
	}
	return &sub, nil
}

// ChooseSubtitle records which subtitle an account wants with a file. Nil is
// none, which is remembered as an answer rather than as never having asked.
func (d *DB) ChooseSubtitle(ctx context.Context, userID, partID int64, sub *domain.Subtitle) error {
	chosen := domain.Subtitle{StreamIndex: -1}
	if sub != nil {
		chosen = *sub
	}
	if _, err := d.sql.ExecContext(ctx,
		`INSERT INTO subtitle_choices (user_id, part_id, off, external, stream_index, path)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(user_id, part_id) DO UPDATE SET
		   off = excluded.off,
		   external = excluded.external,
		   stream_index = excluded.stream_index,
		   path = excluded.path`,
		userID, partID, sub == nil, chosen.External, chosen.StreamIndex, chosen.Path); err != nil {
		return fmt.Errorf("choose subtitle: %w", err)
	}
	return nil
}

// ChosenSubtitles is the subtitle an account has chosen for each file of a set
// of items, as the ids those subtitles have now. A choice whose subtitle is
// gone is left out.
func (d *DB) ChosenSubtitles(ctx context.Context, userID int64, itemIDs []int64) (map[int64]bool, error) {
	if len(itemIDs) == 0 {
		return nil, nil
	}
	clause, args := inClause(itemIDs)
	rows, err := d.sql.QueryContext(ctx,
		`SELECT subtitles.id
		   FROM subtitles JOIN subtitle_choices AS choice
		     ON choice.part_id = subtitles.part_id
		    AND choice.external = subtitles.external
		    AND choice.stream_index = subtitles.stream_index
		    AND choice.path = subtitles.path
		  WHERE choice.user_id = ? AND choice.off = 0
		    AND subtitles.item_id IN (`+clause+`)`, append([]any{userID}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("read subtitle choices: %w", err)
	}
	defer rows.Close()

	out := make(map[int64]bool)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan subtitle choice: %w", err)
		}
		out[id] = true
	}
	return out, rows.Err()
}
