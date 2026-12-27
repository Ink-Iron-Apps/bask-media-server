package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/inknironapps/bask-media-server/internal/domain"
)

// replaceStreamsTx rewrites what is known to be inside one file. Wholesale,
// because a file that was replaced has nothing to do with what it replaced.
func replaceStreamsTx(ctx context.Context, tx *sql.Tx, itemID, partID int64, found []domain.Stream) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM streams WHERE part_id = ?`, partID); err != nil {
		return fmt.Errorf("clear streams: %w", err)
	}
	for _, st := range found {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO streams
			   (part_id, stream_index, item_id, video, codec, profile, bit_rate, language, title, is_default,
			    width, height, bit_depth, frame_rate, color_transfer, color_primaries, channels, layout)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			partID, st.Index, itemID, st.Video, st.Codec, st.Profile, st.BitRate, st.Language, st.Title, st.Default,
			st.Width, st.Height, st.BitDepth, st.FrameRate, st.ColorTransfer, st.ColorPrimaries,
			st.Channels, st.Layout); err != nil {
			return fmt.Errorf("write stream: %w", err)
		}
	}
	return nil
}

// Streams reads what is inside the files of a set of items, in the order the
// files hold it, with the sound each account would hear marked: what it chose,
// or the language it prefers, or the one the file calls its default, or the
// first.
func (d *DB) Streams(ctx context.Context, userID int64, itemIDs []int64) (map[int64][]domain.Stream, error) {
	if len(itemIDs) == 0 {
		return nil, nil
	}
	languages, err := d.UserLanguages(ctx, userID)
	if err != nil {
		return nil, err
	}
	clause, args := inClause(itemIDs)
	only, scope := d.only("items.section_id")
	rows, err := d.sql.QueryContext(ctx,
		`SELECT s.item_id, s.part_id, s.stream_index, s.video, s.codec, s.profile, s.bit_rate, s.language, s.title,
		        s.is_default, s.width, s.height, s.bit_depth, s.frame_rate, s.color_transfer, s.color_primaries,
		        s.channels, s.layout, IFNULL(choice.stream_index = s.stream_index, 0)
		   FROM streams s
		   JOIN items ON items.id = s.item_id
		   LEFT JOIN audio_choices choice ON choice.part_id = s.part_id AND choice.user_id = ?
		  WHERE s.item_id IN (`+clause+`)`+only+`
		  ORDER BY s.part_id, s.stream_index`,
		append(append([]any{userID}, args...), scope...)...)
	if err != nil {
		return nil, fmt.Errorf("read streams: %w", err)
	}
	defer rows.Close()

	out := make(map[int64][]domain.Stream, len(itemIDs))
	for rows.Next() {
		var st domain.Stream
		if err := rows.Scan(&st.ItemID, &st.PartID, &st.Index, &st.Video, &st.Codec, &st.Profile, &st.BitRate,
			&st.Language, &st.Title, &st.Default, &st.Width, &st.Height, &st.BitDepth, &st.FrameRate,
			&st.ColorTransfer, &st.ColorPrimaries, &st.Channels, &st.Layout, &st.Selected); err != nil {
			return nil, fmt.Errorf("scan stream: %w", err)
		}
		out[st.ItemID] = append(out[st.ItemID], st)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read streams: %w", err)
	}
	for _, streams := range out {
		selectAudio(streams, languages.Audio)
	}
	return out, nil
}

// selectAudio sees to it that every file with sound has exactly one piece of
// it marked.
func selectAudio(streams []domain.Stream, language string) {
	best := map[int64]int{}
	rank := func(st domain.Stream) int {
		score := 0
		if st.Selected {
			score += 4
		}
		if language != "" && st.Language == language && !strings.Contains(strings.ToLower(st.Title), "commentary") {
			score += 2
		}
		if st.Default {
			score++
		}
		return score
	}
	for i, st := range streams {
		if st.Video {
			continue
		}
		if held, found := best[st.PartID]; !found || rank(st) > rank(streams[held]) {
			best[st.PartID] = i
		}
	}
	for i := range streams {
		held, found := best[streams[i].PartID]
		streams[i].Selected = found && held == i
	}
}

// ChooseAudio records which sound an account wants with a file. A stream the
// file does not have is [ErrNotFound].
func (d *DB) ChooseAudio(ctx context.Context, userID, partID int64, index int) error {
	res, err := d.sql.ExecContext(ctx,
		`INSERT INTO audio_choices (user_id, part_id, stream_index)
		 SELECT ?, part_id, stream_index FROM streams WHERE part_id = ? AND stream_index = ? AND video = 0
		 ON CONFLICT(user_id, part_id) DO UPDATE SET stream_index = excluded.stream_index`,
		userID, partID, index)
	if err != nil {
		return fmt.Errorf("choose audio: %w", err)
	}
	if written, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("choose audio: %w", err)
	} else if written == 0 {
		return ErrNotFound
	}
	return nil
}
