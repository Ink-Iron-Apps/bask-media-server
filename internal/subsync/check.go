package subsync

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/store"
	"github.com/inknironapps/bask-media-server/internal/subtitles"
)

// Ear hears a video. An interface so a test can run the whole pass without
// ffmpeg and without inventing a film.
type Ear interface {
	Listen(ctx context.Context, path string, duration time.Duration) ([]Profile, error)
}

// Checker goes through the library's subtitle files and records whether each
// is in time.
//
// One video at a time and one ffmpeg at a time. It is a few seconds of
// reading per video, so a large library is a night's work the first time and
// nothing after; doing several at once would mostly make the disk seek.
type Checker struct {
	DB  *store.DB
	Ear Ear
	Log *slog.Logger

	// Progress is told what the pass has done so far, after each file. Called
	// from the pass's own goroutine, so it must not block. Optional.
	Progress func(Result)
}

// Result is what one pass did.
type Result struct {
	Checked   int
	Moved     int
	Unrelated int
}

const batch = 200

// Run listens for every subtitle file nobody has listened for, and for those
// that have changed since. Each answer is saved as it is found, so a pass that
// is stopped carries on where it was.
func (c *Checker) Run(ctx context.Context) (Result, error) {
	var (
		result Result
		after  int64
		// The files of one video follow each other, and what was heard in it
		// serves them all.
		heard     []Profile
		heardPart int64
	)
	for {
		tasks, err := c.DB.TimingTasks(ctx, after, batch)
		if err != nil {
			return result, err
		}
		if len(tasks) == 0 {
			return result, nil
		}
		for _, task := range tasks {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			after = task.Subtitle.ID

			info, err := os.Stat(task.Subtitle.Path)
			if err != nil {
				// Moved, or on a disk that is not there right now. Either way
				// not an answer.
				continue
			}
			if task.Subtitle.Timing.Verdict != "" && subtitles.SameFile(info, task.Subtitle.Timing) {
				continue
			}
			if _, err := os.Stat(task.Part.Path); err != nil {
				continue
			}
			body, err := subtitles.Read(task.Subtitle.Path)
			if err != nil {
				c.logger().Warn("could not read a subtitle to time it", "path", task.Subtitle.Path, "error", err)
				continue
			}

			timing := domain.Timing{Verdict: domain.TimingUnsure, Speed: 1}
			if cues := SpokenCues(body); len(cues) >= fewestCues && StretchFor(task.Duration) > 0 {
				if heardPart != task.Part.ID {
					heard, err = c.Ear.Listen(ctx, task.Part.Path, task.Duration)
					switch {
					case ctx.Err() != nil:
						return result, ctx.Err()
					case errors.Is(err, context.DeadlineExceeded):
						c.logger().Warn("gave up listening to a file that was too slow to read", "path", task.Part.Path)
						continue
					case err != nil:
						// No sound, or none ffmpeg can read, which will be no
						// different next time: recorded as unsure.
						c.logger().Debug("could not listen to a file", "path", task.Part.Path, "error", err)
					}
					heardPart = task.Part.ID
				}
				timing = Align(heard, cues)
			}
			timing.Size, timing.ModifiedAt = info.Size(), info.ModTime()
			if err := c.DB.SaveTiming(ctx, task.Part, task.Subtitle.Path, timing); err != nil {
				return result, err
			}

			result.Checked++
			switch timing.Verdict {
			case domain.TimingWrong:
				result.Moved++
				c.logger().Info("a subtitle was out of time and is now corrected", "path", task.Subtitle.Path,
					"speed", timing.Speed, "delay", timing.Delay.String())
			case domain.TimingUnrelated:
				result.Unrelated++
				c.logger().Info("a subtitle does not belong to its video", "path", task.Subtitle.Path)
			}
			if c.Progress != nil {
				c.Progress(result)
			}
		}
	}
}

func (c *Checker) logger() *slog.Logger {
	if c.Log != nil {
		return c.Log
	}
	return slog.Default()
}
