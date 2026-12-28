package store

import (
	"context"
	"fmt"
	"strings"

	"github.com/inknironapps/bask-media-server/internal/domain"
)

// The listings behind the rows of a home screen, and the ones that reach
// below the top of a library.

// Nested is a listing of what lives inside something else: seasons,
// episodes, albums, tracks.
type Nested struct {
	// Section is one library, and zero is every library.
	Section int64
	Kind    domain.Kind
	// Above narrows to what is under any of these, one level down or two.
	Above []int64
	// Season narrows to one season, by its number.
	Season *int
	Page
}

// nestedOrder is a show at a time and an episode at a time within it.
const nestedOrder = `COALESCE(g.sort_title, p.sort_title), COALESCE(g.id, p.id), p.idx, i.disc, i.idx, i.id`

// Inside lists what a [Nested] asks for.
func (d *DB) Inside(ctx context.Context, want Nested) ([]domain.Item, int, error) {
	if want.Section != 0 && !d.canSee(want.Section) {
		return nil, 0, nil
	}
	where, args := d.only("i.section_id")
	where = "i.kind = ? AND i.extra = ''" + where
	args = append([]any{string(want.Kind)}, args...)
	if want.Section != 0 {
		where += " AND i.section_id = ?"
		args = append(args, want.Section)
	}
	if len(want.Above) > 0 {
		marks := strings.TrimSuffix(strings.Repeat("?,", len(want.Above)), ",")
		where += " AND (i.parent_id IN (" + marks + ") OR p.parent_id IN (" + marks + "))"
		for range 2 {
			for _, id := range want.Above {
				args = append(args, id)
			}
		}
	}
	if want.Season != nil {
		if want.Kind == domain.KindSeason {
			where += " AND i.idx = ?"
		} else {
			where += " AND p.idx = ?"
		}
		args = append(args, *want.Season)
	}
	from := ` FROM items i LEFT JOIN items p ON p.id = i.parent_id LEFT JOIN items g ON g.id = p.parent_id WHERE ` + where

	var total int
	if err := d.sql.QueryRowContext(ctx, `SELECT COUNT(*)`+from, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count what is inside: %w", err)
	}
	order := nestedOrder
	switch want.Sort {
	case SortAdded, SortDuration, SortYear:
		direction := ""
		if want.Desc {
			direction = " DESC"
		}
		order = "i." + sortColumns[want.Sort] + direction + ", i.id" + direction
	}
	offset, limit := want.Window(500)
	rows, err := d.sql.QueryContext(ctx,
		`SELECT `+prefixed("i", itemColumns)+from+` ORDER BY `+order+` LIMIT ? OFFSET ?`,
		append(args, limit, offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("list what is inside: %w", err)
	}
	defer rows.Close()
	items, err := d.collect(ctx, rows)
	return items, total, err
}

// LatestShows is a television library by its newest episode: the show whose
// episode arrived this morning is what is new, not the episode's name.
func (d *DB) LatestShows(ctx context.Context, sectionID int64, page Page) ([]domain.Item, int, error) {
	if !d.canSee(sectionID) {
		return nil, 0, nil
	}
	rated, ceiling := d.onlyRated("i.section_id")
	args := append([]any{sectionID}, ceiling...)
	var total int
	if err := d.sql.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM items i WHERE i.section_id = ? AND i.kind = 'show'`+rated, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count shows: %w", err)
	}
	offset, limit := page.Window(500)
	rows, err := d.sql.QueryContext(ctx,
		`SELECT `+prefixed("i", itemColumns)+` FROM items i
		   LEFT JOIN (
		     SELECT season.parent_id AS show_id, MAX(episode.added_at) AS latest
		       FROM items episode JOIN items season ON season.id = episode.parent_id
		      WHERE episode.section_id = ? AND episode.kind = 'episode'
		      GROUP BY season.parent_id
		   ) newest ON newest.show_id = i.id
		  WHERE i.section_id = ? AND i.kind = 'show'`+rated+`
		  ORDER BY COALESCE(newest.latest, i.added_at) DESC, i.id DESC LIMIT ? OFFSET ?`,
		append(append([]any{sectionID}, args...), limit, offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("list the latest shows: %w", err)
	}
	defer rows.Close()
	items, err := d.collect(ctx, rows)
	return items, total, err
}

// Leaves is how many things to play are in a container, and how many of them
// somebody has finished.
type Leaves struct{ All, Seen int }

// LeafCounts answers for a page of shows, seasons, artists and albums at once.
func (d *DB) LeafCounts(ctx context.Context, userID int64, ids []int64) (map[int64]Leaves, error) {
	out := make(map[int64]Leaves, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	only, scope := d.only("leaf.section_id")
	half := func(above, join string) (string, []any) {
		args := make([]any, 0, len(ids)+len(scope)+1)
		args = append(args, userID)
		for _, id := range ids {
			args = append(args, id)
		}
		return `SELECT ` + above + ` AS holder, COUNT(*) AS every, SUM(IFNULL(seen.watched, 0)) AS seen
			  FROM items leaf ` + join + `
			  LEFT JOIN progress seen ON seen.item_id = leaf.id AND seen.user_id = ?
			 WHERE ` + above + ` IN (` + marks + `) AND leaf.extra = ''
			   AND leaf.kind IN ('episode','track')` + only + ` GROUP BY ` + above, append(args, scope...)
	}
	near, args := half("leaf.parent_id", "")
	far, more := half("middle.parent_id", "JOIN items middle ON middle.id = leaf.parent_id")
	rows, err := d.sql.QueryContext(ctx, near+` UNION ALL `+far, append(args, more...)...)
	if err != nil {
		return nil, fmt.Errorf("count what was watched: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id   int64
			here Leaves
		)
		if err := rows.Scan(&id, &here.All, &here.Seen); err != nil {
			return nil, fmt.Errorf("count what was watched: %w", err)
		}
		held := out[id]
		out[id] = Leaves{All: held.All + here.All, Seen: held.Seen + here.Seen}
	}
	return out, rows.Err()
}

// ByProvider finds what was matched to any of these ids.
func (d *DB) ByProvider(ctx context.Context, kind domain.Kind, ids []string) ([]domain.Item, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	only, scope := d.only("section_id")
	args := []any{string(kind)}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := d.sql.QueryContext(ctx,
		`SELECT `+itemColumns+` FROM items WHERE kind = ? AND provider_id IN (`+
			strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+`)`+only+` ORDER BY id LIMIT 50`,
		append(args, scope...)...)
	if err != nil {
		return nil, fmt.Errorf("find by provider id: %w", err)
	}
	defer rows.Close()
	return d.collect(ctx, rows)
}
