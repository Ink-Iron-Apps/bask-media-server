package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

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

// scanSubtitle reads subtitleColumns, then timingColumns, then whatever else
// the query asked for.
func scanSubtitle(row interface{ Scan(...any) error }, more ...any) (domain.Subtitle, error) {
	var (
		sub             domain.Subtitle
		delay, modified int64
	)
	err := row.Scan(append([]any{&sub.ID, &sub.ItemID, &sub.PartID, &sub.External, &sub.StreamIndex,
		&sub.Path, &sub.Codec, &sub.Language, &sub.Title, &sub.Forced, &sub.Default, &sub.Hearing,
		&sub.Timing.Verdict, &sub.Timing.Speed, &delay, &sub.Timing.Refused, &sub.Timing.Size, &modified}, more...)...)
	sub.Timing.Delay, sub.Timing.ModifiedAt = millisDuration(delay), fromMillis(modified)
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
		`SELECT `+prefixed("subtitles", subtitleColumns)+`, `+timingColumns+`
		   FROM subtitles JOIN items ON items.id = subtitles.item_id`+timingJoin+`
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
		`SELECT `+prefixed("subtitles", subtitleColumns)+`, `+timingColumns+`
		   FROM subtitles JOIN items ON items.id = subtitles.item_id`+timingJoin+`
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

// SelectSubtitles marks, in each file of a set of items, the subtitle that is
// on for an account: the one it chose, or the best one in the language it
// reads where it never chose. A file it turned them off for has none.
//
// A choice whose subtitle is gone counts as never having chosen.
func (d *DB) SelectSubtitles(ctx context.Context, userID int64, found map[int64][]domain.Subtitle) error {
	if len(found) == 0 {
		return nil
	}
	languages, err := d.UserLanguages(ctx, userID)
	if err != nil {
		return err
	}
	ids := make([]int64, 0, len(found))
	for id := range found {
		ids = append(ids, id)
	}
	clause, args := inClause(ids)
	rows, err := d.sql.QueryContext(ctx,
		`SELECT choice.part_id, choice.off, choice.external, choice.stream_index, choice.path
		   FROM subtitle_choices AS choice JOIN parts ON parts.id = choice.part_id
		  WHERE choice.user_id = ? AND parts.item_id IN (`+clause+`)`, append([]any{userID}, args...)...)
	if err != nil {
		return fmt.Errorf("read subtitle choices: %w", err)
	}
	defer rows.Close()

	type choice struct {
		off bool
		sub domain.Subtitle
	}
	choices := map[int64]choice{}
	for rows.Next() {
		var (
			part int64
			c    choice
		)
		if err := rows.Scan(&part, &c.off, &c.sub.External, &c.sub.StreamIndex, &c.sub.Path); err != nil {
			return fmt.Errorf("scan subtitle choice: %w", err)
		}
		choices[part] = c
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read subtitle choices: %w", err)
	}

	for _, subs := range found {
		best, score := map[int64]int{}, map[int64]int{}
		for i, sub := range subs {
			c, chose := choices[sub.PartID]
			rank := 0
			switch {
			case chose && c.off:
			case chose && c.sub.External == sub.External && c.sub.StreamIndex == sub.StreamIndex && c.sub.Path == sub.Path:
				rank = 1 << 10
			default:
				rank = subtitleRank(sub, languages.Subtitles)
			}
			if rank > score[sub.PartID] {
				best[sub.PartID], score[sub.PartID] = i, rank
			}
		}
		for i := range subs {
			held, any := best[subs[i].PartID]
			subs[i].Selected = any && held == i
		}
	}
	return nil
}

// subtitleRank is how good a subtitle is for somebody who reads a language,
// zero for no use at all.
//
// Everything said comes before only what is foreign. One inside the file comes
// before one beside it, because it was timed against this very film and a file
// that was fetched may not have been. One that says no language is better than
// nothing, and so is one that was found not to follow this film at all, but
// only where there is no other.
func subtitleRank(sub domain.Subtitle, language string) int {
	if language == "" || strings.Contains(strings.ToLower(sub.Title), "commentary") {
		return 0
	}
	rank := 1
	switch sub.Language {
	case language:
		rank += 32
	case "", "und":
	default:
		return 0
	}
	if sub.Timing.Verdict == domain.TimingUnrelated {
		return 1
	}
	if !sub.Forced {
		rank += 16
	}
	if sub.Text() {
		rank += 8
	}
	if !sub.External {
		rank += 4
	}
	if !sub.Hearing {
		rank += 2
	}
	return rank
}
