package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/inknironapps/bask-media-server/internal/domain"
)

// Badges is what to write on a poster: how sharp the picture is, whether it
// is HDR, and the best kind of sound. Empty for a library that does not want
// them, and for anything that is not a film, a series or a season.
//
// A film is judged by its best copy, since that is the one worth choosing. A
// series is judged by its worst episode, so it never promises a picture that
// one of its episodes has not got.
func (d *DB) Badges(ctx context.Context, item *domain.Item) ([]string, error) {
	var under string
	switch item.Kind {
	case domain.KindMovie:
		under = `SELECT ?`
	case domain.KindSeason:
		under = `SELECT id FROM items WHERE parent_id = ?`
	case domain.KindShow:
		under = `SELECT e.id FROM items s JOIN items e ON e.parent_id = s.id WHERE s.parent_id = ?`
	default:
		return nil, nil
	}

	var settings string
	err := d.sql.QueryRowContext(ctx, `SELECT settings FROM sections WHERE id = ?`, item.SectionID).Scan(&settings)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read badges: %w", err)
	}
	if !parseSectionSettings(settings).Badges {
		return nil, nil
	}

	rows, err := d.sql.QueryContext(ctx,
		`SELECT item_id, video, width, height, color_transfer, profile, title FROM streams
		  WHERE item_id IN (`+under+`)`, item.ID)
	if err != nil {
		return nil, fmt.Errorf("read badges: %w", err)
	}
	defer rows.Close()

	type quality struct {
		lines       int
		hdr         bool
		atmos, dtsx bool
	}
	found := map[int64]*quality{}
	for rows.Next() {
		var (
			id                       int64
			video                    bool
			width, height            int
			transfer, profile, title string
		)
		if err := rows.Scan(&id, &video, &width, &height, &transfer, &profile, &title); err != nil {
			return nil, fmt.Errorf("read badges: %w", err)
		}
		q := found[id]
		if q == nil {
			q = &quality{}
			found[id] = q
		}
		if video {
			q.lines = max(q.lines, lines(width, height))
			q.hdr = q.hdr || transfer == "smpte2084" || transfer == "arib-std-b67"
			continue
		}
		sound := strings.ToLower(profile + " " + title)
		q.atmos = q.atmos || strings.Contains(sound, "atmos")
		q.dtsx = q.dtsx || strings.Contains(sound, "dts:x") || strings.Contains(sound, "dts-x")
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read badges: %w", err)
	}
	if len(found) == 0 {
		return nil, nil
	}

	all := quality{lines: 1 << 30, hdr: true, atmos: true, dtsx: true}
	for _, q := range found {
		all.lines = min(all.lines, q.lines)
		all.hdr = all.hdr && q.hdr
		all.atmos = all.atmos && q.atmos
		all.dtsx = all.dtsx && q.dtsx
	}
	var out []string
	switch {
	case all.lines >= 2160:
		out = append(out, "4K")
	case all.lines > 0:
		out = append(out, fmt.Sprintf("%dp", all.lines))
	}
	if all.hdr {
		out = append(out, "HDR")
	}
	switch {
	case all.atmos:
		out = append(out, "Atmos")
	case all.dtsx:
		out = append(out, "DTS:X")
	}
	return out, nil
}

// lines is the size a picture is sold as. By its width as much as its height,
// because a widescreen film has its black bars cut off: 1920 by 800 is 1080p.
// Zero for anything too small to boast of.
func lines(width, height int) int {
	switch {
	case width >= 3200 || height >= 1800:
		return 2160
	case width >= 1700 || height >= 1000:
		return 1080
	case width >= 1100 || height >= 700:
		return 720
	}
	return 0
}
