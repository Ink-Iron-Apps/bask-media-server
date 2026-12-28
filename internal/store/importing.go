package store

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
)

// Writing down what another server knew. Kept apart from the paths a client
// uses, because an import has what a client never does: the date something
// really happened, and thousands of rows of it at once.

// PathKey is a file's path as two servers can agree on it. Windows paths are
// the same file whichever way the slashes lean and whatever the case.
func PathKey(path string) string {
	return strings.ToLower(strings.ReplaceAll(path, `\`, "/"))
}

// ItemsByPath is every file in the library, by [PathKey].
func (d *DB) ItemsByPath(ctx context.Context) (map[string]int64, error) {
	rows, err := d.sql.QueryContext(ctx, `SELECT path, item_id FROM parts`)
	if err != nil {
		return nil, fmt.Errorf("read paths: %w", err)
	}
	defer rows.Close()

	out := make(map[string]int64)
	for rows.Next() {
		var (
			path string
			id   int64
		)
		if err := rows.Scan(&path, &id); err != nil {
			return nil, fmt.Errorf("scan path: %w", err)
		}
		out[PathKey(path)] = id
	}
	return out, rows.Err()
}

// ImportProgress writes positions and watched state dated when they happened,
// and returns how many it wrote.
//
// Anything already recorded here more recently is left alone, so importing
// again, or after having started to use this server, takes nothing back.
func (d *DB) ImportProgress(ctx context.Context, entries []domain.Progress) (int, error) {
	written, err := d.importProgress(ctx, entries)
	if err != nil || written == 0 {
		return written, err
	}
	books, err := d.placesInBooks(ctx, entries)
	if err != nil {
		return written, err
	}
	// Not counted: they are the same listening, said once for the book.
	_, err = d.importProgress(ctx, books)
	return written, err
}

// placesInBooks is how far each audiobook has been listened to, from progress
// in its files. A server that keeps books as albums has a place in every file,
// and the one heard last is where somebody is.
func (d *DB) placesInBooks(ctx context.Context, entries []domain.Progress) ([]domain.Progress, error) {
	type listener struct{ user, book int64 }
	latest := map[listener]domain.Progress{}
	for _, entry := range entries {
		part, err := d.bookPart(ctx, entry.ItemID)
		if err != nil {
			return nil, err
		}
		place, moved := part.inBook(entry)
		if !moved {
			continue
		}
		place.UpdatedAt = entry.UpdatedAt
		if domain.BookFinished(place.Offset, place.Duration) {
			place.Watched, place.ViewCount = true, 1
		}
		who := listener{entry.UserID, part.bookID}
		had, found := latest[who]
		// Files marked heard in one go share a moment, and the furthest of
		// them is the one that counts.
		if by := place.UpdatedAt.Compare(had.UpdatedAt); !found || by > 0 || by == 0 && place.Offset > had.Offset {
			latest[who] = place
		}
	}
	return slices.Collect(maps.Values(latest)), nil
}

func (d *DB) importProgress(ctx context.Context, entries []domain.Progress) (int, error) {
	return d.importing(ctx, "progress",
		`INSERT INTO progress (user_id, item_id, offset_ms, duration_ms, watched, view_count, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(user_id, item_id) DO UPDATE SET
		   offset_ms = excluded.offset_ms,
		   duration_ms = excluded.duration_ms,
		   watched = excluded.watched,
		   view_count = MAX(excluded.view_count, progress.view_count),
		   updated_at = excluded.updated_at
		 WHERE excluded.updated_at > progress.updated_at`,
		len(entries), func(i int) []any {
			p := entries[i]
			return []any{p.UserID, p.ItemID, p.Offset.Milliseconds(), p.Duration.Milliseconds(),
				p.Watched, p.ViewCount, millis(p.UpdatedAt.UTC())}
		})
}

// ImportHistory writes finished plays, and returns how many were new. The same
// play of the same thing by the same account is one row however often it is
// imported.
func (d *DB) ImportHistory(ctx context.Context, plays []NewWatch) (int, error) {
	return d.importing(ctx, "history",
		`INSERT INTO history
		   (user_id, user_name, item_id, title, subtitle, kind, surface, client,
		    started_at, ended_at, position_ms, duration_ms, complete)
		 SELECT ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?9, ?10, ?10, 1
		  WHERE NOT EXISTS (
		    SELECT 1 FROM history
		     WHERE user_id = ?1 AND started_at = ?9 AND title = ?4 AND subtitle = ?5)`,
		len(plays), func(i int) []any {
			p := plays[i]
			return []any{p.UserID, p.Name, nullableID(p.ItemID), p.Title, p.Subtitle, string(p.Kind),
				p.Surface, p.Client, millis(p.Started.UTC()), p.Length.Milliseconds()}
		})
}

// importing runs one statement per row in one transaction and counts the rows
// that changed something.
func (d *DB) importing(ctx context.Context, what, statement string, count int, args func(i int) []any) (int, error) {
	if count == 0 {
		return 0, nil
	}
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("import %s: %w", what, err)
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx, statement)
	if err != nil {
		return 0, fmt.Errorf("import %s: %w", what, err)
	}
	defer stmt.Close()

	written := 0
	for i := range count {
		var res sql.Result
		if res, err = stmt.ExecContext(ctx, args(i)...); err != nil {
			return 0, fmt.Errorf("import %s: %w", what, err)
		}
		changed, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("import %s: %w", what, err)
		}
		written += int(changed)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("import %s: %w", what, err)
	}
	return written, nil
}

// ImportedAt is a Unix time as another server writes it, zero staying zero.
func ImportedAt(unix int64) time.Time {
	if unix <= 0 {
		return time.Time{}
	}
	return time.Unix(unix, 0).UTC()
}
