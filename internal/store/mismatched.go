package store

import (
	"context"
	"fmt"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
)

// Videos whose subtitle files all belong to something else.

// askAgainAfter is how long a video is left alone once everything on offer
// for it has been tried. New subtitles do turn up, but not by tomorrow.
const askAgainAfter = 30 * 24 * time.Hour

// mismatched picks a video with a subtitle that follows it nowhere, no
// subtitle that does, and none in English inside it. The placeholder is when
// having tried everything stops counting.
const mismatched = ` FROM parts JOIN items ON items.id = parts.item_id
	WHERE EXISTS (SELECT 1 FROM subtitles` + timingJoin + `
	               WHERE subtitles.part_id = parts.id AND timing.verdict = 'unrelated' AND ` + timeable + `)
	  AND NOT EXISTS (SELECT 1 FROM subtitles` + timingJoin + `
	               WHERE subtitles.part_id = parts.id AND timing.verdict IN ('right', 'wrong') AND NOT timing.refused)
	  AND NOT EXISTS (SELECT 1 FROM subtitles
	               WHERE subtitles.part_id = parts.id AND NOT subtitles.external AND NOT subtitles.forced
	                 AND subtitles.language IN ('en', 'eng'))
	  AND NOT EXISTS (SELECT 1 FROM subtitle_tries
	               WHERE subtitle_tries.part_id = parts.id AND subtitle_tries.handle = '' AND subtitle_tries.tried_at > ?)`

// MismatchedCount is how many videos need another subtitle.
func (d *DB) MismatchedCount(ctx context.Context, now time.Time) (int, error) {
	var n int
	if err := d.sql.QueryRowContext(ctx, `SELECT COUNT(*)`+mismatched, millis(now.Add(-askAgainAfter))).Scan(&n); err != nil {
		return 0, fmt.Errorf("count videos without a matching subtitle: %w", err)
	}
	return n, nil
}

// Mismatched lists the videos that need another subtitle: films first, then
// episodes. The task's subtitle is
// empty.
func (d *DB) Mismatched(ctx context.Context, now time.Time) ([]TimingTask, error) {
	rows, err := d.sql.QueryContext(ctx,
		`SELECT parts.id, parts.item_id, parts.path, parts.size, parts.modified_at, items.duration_ms`+mismatched+`
		  ORDER BY items.kind = 'episode', parts.id`, millis(now.Add(-askAgainAfter)))
	if err != nil {
		return nil, fmt.Errorf("list videos without a matching subtitle: %w", err)
	}
	defer rows.Close()

	var out []TimingTask
	for rows.Next() {
		var (
			task               TimingTask
			modified, duration int64
		)
		if err := rows.Scan(&task.Part.ID, &task.Part.ItemID, &task.Part.Path, &task.Part.Size, &modified, &duration); err != nil {
			return nil, fmt.Errorf("scan video without a matching subtitle: %w", err)
		}
		task.Part.ModifiedAt, task.Duration = fromMillis(modified), millisDuration(duration)
		out = append(out, task)
	}
	return out, rows.Err()
}

// SubtitleTries is which subtitles on offer have been tried for a video.
func (d *DB) SubtitleTries(ctx context.Context, part domain.Part) (map[string]bool, error) {
	rows, err := d.sql.QueryContext(ctx, `SELECT handle FROM subtitle_tries WHERE part_id = ? AND handle <> ''`, part.ID)
	if err != nil {
		return nil, fmt.Errorf("list subtitles tried: %w", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var handle string
		if err := rows.Scan(&handle); err != nil {
			return nil, fmt.Errorf("list subtitles tried: %w", err)
		}
		out[handle] = true
	}
	return out, rows.Err()
}

// SubtitleTried records that a subtitle was tried for a video. An empty
// handle means there is nothing left on offer to try.
func (d *DB) SubtitleTried(ctx context.Context, part domain.Part, handle string, now time.Time) error {
	if _, err := d.sql.ExecContext(ctx,
		`INSERT INTO subtitle_tries (part_id, handle, tried_at) VALUES (?, ?, ?)
		 ON CONFLICT(part_id, handle) DO UPDATE SET tried_at = excluded.tried_at`,
		part.ID, handle, millis(now)); err != nil {
		return fmt.Errorf("record subtitle tried: %w", err)
	}
	return nil
}
