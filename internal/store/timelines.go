package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
)

// Timelines: the films and episodes of one universe in one order.
//
// The library's, like a collection, and offered to everybody. Somebody who
// wants one gets a playlist of their own made from it, which every client
// already knows how to list and play, and which keeps up with the timeline
// until they change it by hand. From then on it is theirs.

// Timeline is one of them.
type Timeline struct {
	ID     int64
	Title  string
	Source string

	// Story means it is in the order somebody arranged, and not in the order
	// things came out.
	Story bool

	// Held is how many of its places the asking handle can fill, and Missing
	// what a story's list names that the library does not have.
	Held    int
	Missing []string

	// PlaylistID is the asking account's own copy, and zero without one.
	PlaylistID int64

	UpdatedAt time.Time
}

// SaveTimeline writes a timeline, replacing the one from the same source.
//
// Each place holds every copy the library has of that film or episode, and
// a playlist gets the first of them its owner may see.
func (d *DB) SaveTimeline(ctx context.Context, line Timeline, places [][]int64) (int64, error) {
	if line.Missing == nil {
		line.Missing = []string{}
	}
	missing, err := json.Marshal(line.Missing)
	if err != nil {
		return 0, err
	}
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("save timeline: %w", err)
	}
	defer tx.Rollback()

	var id int64
	if err := tx.QueryRowContext(ctx,
		`INSERT INTO timelines (source, title, story, missing, updated_at) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(source) DO UPDATE SET title = excluded.title, story = excluded.story,
		   missing = excluded.missing, updated_at = excluded.updated_at
		 RETURNING id`,
		line.Source, line.Title, line.Story, string(missing), millis(time.Now().UTC())).Scan(&id); err != nil {
		return 0, fmt.Errorf("save timeline: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM timeline_items WHERE timeline_id = ?`, id); err != nil {
		return 0, fmt.Errorf("save timeline: %w", err)
	}
	for place, copies := range places {
		for rank, item := range copies {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO timeline_items (timeline_id, place, rank, item_id) VALUES (?, ?, ?, ?)`,
				id, place, rank, item); err != nil {
				return 0, fmt.Errorf("save timeline: %w", err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("save timeline: %w", err)
	}
	return id, nil
}

// DeleteTimeline takes one away. Playlists made from it stay, as they are.
func (d *DB) DeleteTimeline(ctx context.Context, id int64) error {
	res, err := d.sql.ExecContext(ctx, `DELETE FROM timelines WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete timeline: %w", err)
	}
	return affected(res, "timeline")
}

// Timelines lists them by name, with what this handle can see of each and
// which playlist, if any, one account made from it.
func (d *DB) Timelines(ctx context.Context, userID int64) ([]Timeline, error) {
	only, scope := d.only("i.section_id")
	args := append(scope, userID)
	rows, err := d.sql.QueryContext(ctx,
		`SELECT t.id, t.source, t.title, t.story, t.missing, t.updated_at,
		        (SELECT COUNT(DISTINCT e.place) FROM timeline_items e JOIN items i ON i.id = e.item_id
		          WHERE e.timeline_id = t.id`+only+`),
		        IFNULL((SELECT MIN(p.id) FROM playlists p WHERE p.timeline_id = t.id AND p.user_id = ?), 0)
		   FROM timelines t ORDER BY t.title, t.story, t.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("list timelines: %w", err)
	}
	defer rows.Close()
	var out []Timeline
	for rows.Next() {
		var (
			one     Timeline
			missing string
			updated int64
		)
		if err := rows.Scan(&one.ID, &one.Source, &one.Title, &one.Story, &missing, &updated, &one.Held, &one.PlaylistID); err != nil {
			return nil, fmt.Errorf("list timelines: %w", err)
		}
		if err := json.Unmarshal([]byte(missing), &one.Missing); err != nil {
			return nil, fmt.Errorf("list timelines: %w", err)
		}
		one.UpdatedAt = fromMillis(updated)
		out = append(out, one)
	}
	return out, rows.Err()
}

// PlaylistFromTimeline gives an account its own playlist of a timeline, or
// the one it already has.
func (d *DB) PlaylistFromTimeline(ctx context.Context, userID, timelineID int64) (*domain.Playlist, error) {
	var title string
	err := d.sql.QueryRowContext(ctx, `SELECT title FROM timelines WHERE id = ?`, timelineID).Scan(&title)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read timeline: %w", err)
	}
	var had int64
	err = d.sql.QueryRowContext(ctx,
		`SELECT id FROM playlists WHERE timeline_id = ? AND user_id = ? ORDER BY id LIMIT 1`, timelineID, userID).Scan(&had)
	if err == nil {
		return d.Playlist(ctx, userID, had)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("read timeline: %w", err)
	}

	wanted, err := d.timelineFor(ctx, timelineID, nil)
	if err != nil {
		return nil, err
	}
	if len(wanted) == 0 {
		// As far as this account is concerned there is no such thing.
		return nil, ErrNotFound
	}
	made, err := d.CreatePlaylist(ctx, userID, title)
	if err != nil {
		return nil, err
	}
	if err := d.arrange(ctx, made.ID, nil, wanted); err != nil {
		return nil, err
	}
	if _, err := d.sql.ExecContext(ctx,
		`UPDATE playlists SET timeline_id = ? WHERE id = ?`, timelineID, made.ID); err != nil {
		return nil, fmt.Errorf("make playlist: %w", err)
	}
	return d.Playlist(ctx, userID, made.ID)
}

// FollowTimelines brings the playlists made from timelines up to date, except
// those somebody has changed.
func (d *DB) FollowTimelines(ctx context.Context) error {
	rows, err := d.sql.QueryContext(ctx,
		`SELECT id, user_id, timeline_id FROM playlists WHERE timeline_id IS NOT NULL ORDER BY id`)
	if err != nil {
		return fmt.Errorf("list followed playlists: %w", err)
	}
	type followed struct{ playlist, user, timeline int64 }
	var all []followed
	for rows.Next() {
		var one followed
		if err := rows.Scan(&one.playlist, &one.user, &one.timeline); err != nil {
			rows.Close()
			return fmt.Errorf("list followed playlists: %w", err)
		}
		all = append(all, one)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	for _, one := range all {
		// As its owner sees the library, so that nothing they may not watch
		// is added on their behalf.
		cred, err := d.CredentialForUser(ctx, one.user)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		have, err := d.entriesOf(ctx, one.playlist)
		if err != nil {
			return err
		}
		wanted, err := d.Scoped(cred).timelineFor(ctx, one.timeline, have)
		if err != nil {
			return err
		}
		if len(wanted) == 0 {
			// Far likelier a drive or a grant that is away for now than a
			// universe that has ceased to be.
			continue
		}
		if err := d.arrange(ctx, one.playlist, have, wanted); err != nil {
			return err
		}
	}
	return nil
}

// playlistEntry is one row of a playlist: its own id, and the item.
type playlistEntry struct{ entry, item int64 }

func (d *DB) entriesOf(ctx context.Context, playlist int64) ([]playlistEntry, error) {
	rows, err := d.sql.QueryContext(ctx,
		`SELECT id, item_id FROM playlist_entries WHERE playlist_id = ? ORDER BY position, id`, playlist)
	if err != nil {
		return nil, fmt.Errorf("read playlist: %w", err)
	}
	defer rows.Close()
	var out []playlistEntry
	for rows.Next() {
		var one playlistEntry
		if err := rows.Scan(&one.entry, &one.item); err != nil {
			return nil, fmt.Errorf("read playlist: %w", err)
		}
		out = append(out, one)
	}
	return out, rows.Err()
}

// timelineFor is a timeline as one item per place: the copy already in the
// playlist where there is one, and otherwise the first this handle may see.
func (d *DB) timelineFor(ctx context.Context, timeline int64, have []playlistEntry) ([]int64, error) {
	held := make(map[int64]bool, len(have))
	for _, one := range have {
		held[one.item] = true
	}
	only, scope := d.only("i.section_id")
	rows, err := d.sql.QueryContext(ctx,
		`SELECT e.place, e.item_id FROM timeline_items e JOIN items i ON i.id = e.item_id
		  WHERE e.timeline_id = ?`+only+` ORDER BY e.place, e.rank`, append([]any{timeline}, scope...)...)
	if err != nil {
		return nil, fmt.Errorf("read timeline: %w", err)
	}
	defer rows.Close()
	var out []int64
	last := -1
	for rows.Next() {
		var place int
		var item int64
		if err := rows.Scan(&place, &item); err != nil {
			return nil, fmt.Errorf("read timeline: %w", err)
		}
		switch {
		case place != last:
			out, last = append(out, item), place
		case held[item] && !held[out[len(out)-1]]:
			out[len(out)-1] = item
		}
	}
	return out, rows.Err()
}

// arrange makes a playlist hold exactly these items in this order. An entry
// that stays keeps its id, so a client in the middle of the list is not lost.
func (d *DB) arrange(ctx context.Context, playlist int64, have []playlistEntry, wanted []int64) error {
	if slices.EqualFunc(have, wanted, func(a playlistEntry, b int64) bool { return a.item == b }) {
		return nil
	}
	entries := map[int64][]int64{}
	for _, one := range have {
		entries[one.item] = append(entries[one.item], one.entry)
	}

	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("arrange playlist: %w", err)
	}
	defer tx.Rollback()
	for i, item := range wanted {
		position := int64(i+1) * positionStep
		if left := entries[item]; len(left) > 0 {
			entries[item] = left[1:]
			_, err = tx.ExecContext(ctx, `UPDATE playlist_entries SET position = ? WHERE id = ?`, position, left[0])
		} else {
			_, err = tx.ExecContext(ctx,
				`INSERT INTO playlist_entries (playlist_id, item_id, position) VALUES (?, ?, ?)`, playlist, item, position)
		}
		if err != nil {
			return fmt.Errorf("arrange playlist: %w", err)
		}
	}
	for _, left := range entries {
		for _, entry := range left {
			if _, err := tx.ExecContext(ctx, `DELETE FROM playlist_entries WHERE id = ?`, entry); err != nil {
				return fmt.Errorf("arrange playlist: %w", err)
			}
		}
	}
	if err := touchPlaylist(ctx, tx, playlist); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("arrange playlist: %w", err)
	}
	return nil
}

// keepPlaylist makes a playlist somebody's own, because they have changed
// what is in it. Nothing happens to one that always was.
func keepPlaylist(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, id int64) error {
	if _, err := db.ExecContext(ctx,
		`UPDATE playlists SET timeline_id = NULL WHERE id = ? AND timeline_id IS NOT NULL`, id); err != nil {
		return fmt.Errorf("keep playlist: %w", err)
	}
	return nil
}

// Moment is a film or an episode with what it takes to place it: whose it
// is, and when it came out.
type Moment struct {
	ID   int64
	Kind domain.Kind

	// ProviderID is the film's, or the series' for an episode.
	ProviderID string
	Title      string
	Season     int
	Episode    int
	Year       int
	Aired      time.Time
}

// Moments lists every film and every episode of a series a provider has been
// matched to, films first and episodes in their own order.
func (d *DB) Moments(ctx context.Context) ([]Moment, error) {
	rows, err := d.sql.QueryContext(ctx,
		`SELECT id, kind, provider_id, sort_title, 0, 0, year, aired FROM items
		  WHERE kind = ? AND provider_id <> ''
		 UNION ALL
		 SELECT * FROM (SELECT e.id, e.kind, s.provider_id, s.sort_title, n.idx, e.idx, s.year, e.aired
		   FROM items e JOIN items n ON n.id = e.parent_id JOIN items s ON s.id = n.parent_id
		  WHERE e.kind = ? AND s.provider_id <> '' ORDER BY s.id, n.idx, e.idx, e.id)`,
		string(domain.KindMovie), string(domain.KindEpisode))
	if err != nil {
		return nil, fmt.Errorf("list films and episodes: %w", err)
	}
	defer rows.Close()
	var out []Moment
	for rows.Next() {
		var one Moment
		var aired int64
		if err := rows.Scan(&one.ID, &one.Kind, &one.ProviderID, &one.Title, &one.Season, &one.Episode, &one.Year, &aired); err != nil {
			return nil, fmt.Errorf("list films and episodes: %w", err)
		}
		one.Aired = fromMillis(aired)
		out = append(out, one)
	}
	return out, rows.Err()
}
