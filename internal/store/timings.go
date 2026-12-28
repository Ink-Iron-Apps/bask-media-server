package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
)

// What listening to a video said about the subtitle files beside it.
//
// Kept apart from the subtitles themselves and found by file rather than by
// row: a scan rewrites a file's subtitles wholesale, and hours of listening
// must not be lost to it. Each answer also names the video as it was, so one
// that has been replaced by another cut has its subtitles listened to again.

// timingJoin attaches the answer that is about the files as they are now.
const timingJoin = ` LEFT JOIN subtitle_timings AS timing
	    ON subtitles.external AND timing.part_id = subtitles.part_id AND timing.path = subtitles.path
	   AND EXISTS (SELECT 1 FROM parts WHERE parts.id = timing.part_id
	                  AND parts.size = timing.part_size AND parts.modified_at = timing.part_modified_at)`

const timingColumns = `IFNULL(timing.verdict, ''), IFNULL(timing.speed, 1), IFNULL(timing.delay_ms, 0),
	IFNULL(timing.refused, 0), IFNULL(timing.size, 0), IFNULL(timing.modified_at, 0)`

// timeable picks the subtitles there is any point listening for: text, beside
// the video rather than inside it — one inside was timed with it — and not
// only the foreign parts, which are too few lines to place.
const timeable = `subtitles.external AND NOT subtitles.forced AND items.duration_ms > 0
	AND subtitles.codec IN ('srt', 'subrip', 'ass', 'ssa', 'webvtt', 'vtt')`

// TimingTask is one subtitle file and the video it belongs to.
type TimingTask struct {
	Subtitle domain.Subtitle
	Part     domain.Part
	Duration time.Duration
}

// TimingTasks lists subtitle files in order, those after a given row. It
// includes the ones already answered: whether a file on disk is still the one
// that was measured is only known by looking at it.
func (d *DB) TimingTasks(ctx context.Context, after int64, limit int) ([]TimingTask, error) {
	rows, err := d.sql.QueryContext(ctx,
		`SELECT `+prefixed("subtitles", subtitleColumns)+`, `+timingColumns+`,
		        parts.path, parts.size, parts.modified_at, items.duration_ms
		   FROM subtitles
		   JOIN items ON items.id = subtitles.item_id
		   JOIN parts ON parts.id = subtitles.part_id`+timingJoin+`
		  WHERE subtitles.id > ? AND `+timeable+`
		  ORDER BY subtitles.id LIMIT ?`, after, limit)
	if err != nil {
		return nil, fmt.Errorf("list subtitles to time: %w", err)
	}
	defer rows.Close()

	var out []TimingTask
	for rows.Next() {
		var (
			task               TimingTask
			modified, duration int64
		)
		task.Subtitle, err = scanSubtitle(rows, &task.Part.Path, &task.Part.Size, &modified, &duration)
		if err != nil {
			return nil, fmt.Errorf("scan subtitle to time: %w", err)
		}
		task.Part.ID, task.Part.ItemID = task.Subtitle.PartID, task.Subtitle.ItemID
		task.Part.ModifiedAt, task.Duration = fromMillis(modified), millisDuration(duration)
		out = append(out, task)
	}
	return out, rows.Err()
}

// SaveTiming records what was heard. A new answer replaces the old one and
// any refusal of it: it is about another file.
func (d *DB) SaveTiming(ctx context.Context, part domain.Part, path string, timing domain.Timing) error {
	if _, err := d.sql.ExecContext(ctx,
		`INSERT INTO subtitle_timings
		   (part_id, path, part_size, part_modified_at, size, modified_at, verdict, speed, delay_ms, checked_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(part_id, path) DO UPDATE SET
		   part_size = excluded.part_size,
		   part_modified_at = excluded.part_modified_at,
		   size = excluded.size,
		   modified_at = excluded.modified_at,
		   verdict = excluded.verdict,
		   speed = excluded.speed,
		   delay_ms = excluded.delay_ms,
		   checked_at = excluded.checked_at,
		   refused = 0`,
		part.ID, path, part.Size, millis(part.ModifiedAt), timing.Size, millis(timing.ModifiedAt),
		string(timing.Verdict), timing.Speed, timing.Delay.Milliseconds(), millis(time.Now().UTC())); err != nil {
		return fmt.Errorf("save subtitle timing: %w", err)
	}
	return nil
}

// RefuseTiming takes a correction back, or makes it again.
func (d *DB) RefuseTiming(ctx context.Context, id int64, refused bool) error {
	res, err := d.sql.ExecContext(ctx, `UPDATE subtitle_timings SET refused = ? WHERE id = ?`, refused, id)
	if err != nil {
		return fmt.Errorf("refuse subtitle timing: %w", err)
	}
	if changed, err := res.RowsAffected(); err == nil && changed == 0 {
		return ErrNotFound
	}
	return nil
}

// TimingCounts is what has been heard so far, by verdict, and how many files
// nobody has listened for yet.
type TimingCounts struct {
	Right     int `json:"right"`
	Wrong     int `json:"wrong"`
	Unrelated int `json:"unrelated"`
	Unsure    int `json:"unsure"`
	Waiting   int `json:"waiting"`
}

// TimingCounts adds up the answers about the subtitles there are now.
func (d *DB) TimingCounts(ctx context.Context) (TimingCounts, error) {
	var out TimingCounts
	rows, err := d.sql.QueryContext(ctx,
		`SELECT IFNULL(timing.verdict, ''), COUNT(*)
		   FROM subtitles JOIN items ON items.id = subtitles.item_id`+timingJoin+`
		  WHERE `+timeable+` GROUP BY 1`)
	if err != nil {
		return out, fmt.Errorf("count subtitle timings: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			verdict string
			n       int
		)
		if err := rows.Scan(&verdict, &n); err != nil {
			return out, fmt.Errorf("count subtitle timings: %w", err)
		}
		switch domain.TimingVerdict(verdict) {
		case domain.TimingRight:
			out.Right = n
		case domain.TimingWrong:
			out.Wrong = n
		case domain.TimingUnrelated:
			out.Unrelated = n
		case domain.TimingUnsure:
			out.Unsure = n
		default:
			out.Waiting = n
		}
	}
	return out, rows.Err()
}

// TimedSubtitle is one subtitle file that was not in time, and what it is
// for.
type TimedSubtitle struct {
	ID     int64
	ItemID int64
	Title  string
	// Within is the series and episode number, empty for a film.
	Within   string
	Language string
	Path     string
	domain.Timing
}

// TimedSubtitles lists the files with one verdict, by title.
func (d *DB) TimedSubtitles(ctx context.Context, verdict domain.TimingVerdict, limit int) ([]TimedSubtitle, error) {
	rows, err := d.sql.QueryContext(ctx,
		`SELECT timing.id, items.id, items.title, IFNULL(show.title, ''), IFNULL(season.idx, 0), items.idx,
		        subtitles.language, subtitles.path, timing.speed, timing.delay_ms, timing.refused
		   FROM subtitles
		   JOIN items ON items.id = subtitles.item_id
		   LEFT JOIN items AS season ON season.id = items.parent_id AND season.kind = 'season'
		   LEFT JOIN items AS show ON show.id = season.parent_id`+timingJoin+`
		  WHERE timing.verdict = ? AND `+timeable+`
		  ORDER BY IFNULL(show.sort_title, items.sort_title), season.idx, items.idx, subtitles.path
		  LIMIT ?`, string(verdict), limit)
	if err != nil {
		return nil, fmt.Errorf("list timed subtitles: %w", err)
	}
	defer rows.Close()

	var out []TimedSubtitle
	for rows.Next() {
		var (
			sub             TimedSubtitle
			show            string
			season, episode int
			delay           int64
		)
		if err := rows.Scan(&sub.ID, &sub.ItemID, &sub.Title, &show, &season, &episode,
			&sub.Language, &sub.Path, &sub.Speed, &delay, &sub.Refused); err != nil {
			return nil, fmt.Errorf("scan timed subtitle: %w", err)
		}
		if show != "" {
			sub.Within = strings.TrimSpace(fmt.Sprintf("%s S%02dE%02d", show, season, episode))
		}
		sub.Verdict, sub.Delay = verdict, millisDuration(delay)
		out = append(out, sub)
	}
	return out, rows.Err()
}

// SweepTimings drops answers about files that are gone.
func (d *DB) SweepTimings(ctx context.Context) (int, error) {
	res, err := d.sql.ExecContext(ctx,
		`DELETE FROM subtitle_timings WHERE NOT EXISTS (
		   SELECT 1 FROM subtitles
		    WHERE subtitles.part_id = subtitle_timings.part_id AND subtitles.path = subtitle_timings.path)`)
	if err != nil {
		return 0, fmt.Errorf("sweep subtitle timings: %w", err)
	}
	gone, _ := res.RowsAffected()
	return int(gone), nil
}
