package store

import (
	"context"
	"fmt"

	"github.com/inknironapps/bask-media-server/internal/domain"
)

// RenameScanned moves a library's episodes to the names their files are read
// as now, before a scan looks for them by it. Without this a better reading
// of a filename would be a new episode, and what was watched would stay with
// the old one.
//
// name is given a file and the episode's number. A name that is already taken
// is left alone: the scan then files both copies under that one.
func (d *DB) RenameScanned(ctx context.Context, sectionID int64, name func(path string, number int) string) (int, error) {
	rows, err := d.sql.QueryContext(ctx,
		`SELECT i.id, i.idx, i.scanned_title, MIN(p.path) FROM items i JOIN parts p ON p.item_id = i.id
		  WHERE i.section_id = ? AND i.kind = 'episode' GROUP BY i.id`, sectionID)
	if err != nil {
		return 0, fmt.Errorf("list episode names: %w", err)
	}
	defer rows.Close()
	type change struct {
		id    int64
		title string
	}
	var changes []change
	for rows.Next() {
		var (
			id          int64
			number      int
			title, path string
		)
		if err := rows.Scan(&id, &number, &title, &path); err != nil {
			return 0, fmt.Errorf("list episode names: %w", err)
		}
		if now := name(path, number); now != "" && now != title {
			changes = append(changes, change{id, now})
		}
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("list episode names: %w", err)
	}
	rows.Close()
	if len(changes) == 0 {
		return 0, nil
	}

	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("rename episodes: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	renamed := 0
	for _, c := range changes {
		// What is displayed only follows while it is still the file's name.
		res, err := tx.ExecContext(ctx,
			`UPDATE OR IGNORE items SET
			   sort_title = CASE WHEN title = scanned_title THEN ? ELSE sort_title END,
			   title = CASE WHEN title = scanned_title THEN ? ELSE title END,
			   scanned_title = ?
			 WHERE id = ?`, SortTitle(c.title), c.title, c.title, c.id)
		if err != nil {
			return 0, fmt.Errorf("rename an episode: %w", err)
		}
		if n, err := res.RowsAffected(); err == nil {
			renamed += int(n)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("rename episodes: %w", err)
	}
	return renamed, nil
}

// SetTitle gives a thing its proper title, and its year if it has none, where
// all there is so far is what its file was called.
func (d *DB) SetTitle(ctx context.Context, item domain.Item, title string, year int) error {
	if title != "" {
		if _, err := d.sql.ExecContext(ctx,
			`UPDATE items SET title = ?, sort_title = ? WHERE id = ? AND locked = 0 AND title = scanned_title AND title <> ?`,
			title, SortTitle(title), item.ID, title); err != nil {
			return fmt.Errorf("set title: %w", err)
		}
	}
	if year > 0 && item.Year == 0 {
		if _, err := d.sql.ExecContext(ctx,
			`UPDATE items SET year = ? WHERE id = ? AND locked = 0 AND year = 0`, year, item.ID); err != nil {
			return fmt.Errorf("set year: %w", err)
		}
	}
	return nil
}
