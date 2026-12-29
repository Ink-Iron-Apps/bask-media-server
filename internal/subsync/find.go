package subsync

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/opensubtitles"
	"github.com/inknironapps/bask-media-server/internal/store"
	"github.com/inknironapps/bask-media-server/internal/subtitles"
)

// Shop is where another subtitle can be had. [subtitles.Fetcher] is one.
type Shop interface {
	On(ctx context.Context) bool
	Search(ctx context.Context, item domain.Item, part domain.Part, want subtitles.Want) ([]subtitles.Candidate, error)
	Look(ctx context.Context, part domain.Part, handle string) (text []byte, name string, err error)
	Keep(ctx context.Context, item domain.Item, part domain.Part, text []byte, name string, want subtitles.Want) (*domain.Subtitle, error)
}

// triesPerVideo is how many downloads one video may cost in one pass. The
// service allows a small number a day, and a video whose first few are all
// wrong is most likely filed under the wrong name.
const triesPerVideo = 3

// Finder looks for another subtitle where those beside a video follow what is
// said in it nowhere.
//
// Each one on offer is compared with the sound of the video before it is
// kept, so a pass can only ever add a subtitle that fits. The old ones are
// left where they are.
type Finder struct {
	DB   *store.DB
	Ear  Ear
	Shop Shop
	Log  *slog.Logger

	// Pause is left between videos, so as not to hurry the service.
	Pause time.Duration

	// Progress is told what the pass has done so far, after each video.
	Progress func(Found)
}

// Found is what one pass did.
type Found struct {
	Videos    int
	Replaced  int
	Downloads int

	// OutOfDownloads means the day's allowance ran out, and the rest waits.
	OutOfDownloads bool
}

// Run goes through the videos once. Running out of downloads is an ordinary
// end: what was tried is remembered, and the next pass carries on.
func (f *Finder) Run(ctx context.Context) (Found, error) {
	var result Found
	tasks, err := f.DB.Mismatched(ctx, time.Now())
	if err != nil {
		return result, err
	}
	failures := 0
	for i, task := range tasks {
		if i > 0 && f.Pause > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(f.Pause):
			}
		}
		if err := ctx.Err(); err != nil {
			return result, err
		}
		err := f.video(ctx, task, &result)
		switch {
		case ctx.Err() != nil:
			return result, ctx.Err()
		case errors.Is(err, opensubtitles.ErrQuota):
			result.OutOfDownloads = true
			return result, nil
		case errors.Is(err, subtitles.ErrOff), errors.Is(err, opensubtitles.ErrNoKey),
			errors.Is(err, opensubtitles.ErrSignIn):
			return result, err
		case err != nil:
			f.logger().Warn("could not look for another subtitle", "path", task.Part.Path, "error", err)
			// One video with a problem is that video's. Several in a row is
			// the service, or the disk.
			if failures++; failures == 5 {
				return result, fmt.Errorf("gave up after five videos in a row: %w", err)
			}
		default:
			failures = 0
		}
		result.Videos++
		if f.Progress != nil {
			f.Progress(result)
		}
	}
	return result, nil
}

func (f *Finder) video(ctx context.Context, task store.TimingTask, result *Found) error {
	if _, err := os.Stat(task.Part.Path); err != nil {
		// On a disk that is not there right now, perhaps.
		return nil
	}
	item, err := f.DB.Item(ctx, task.Part.ItemID)
	if err != nil {
		return err
	}
	tried, err := f.DB.SubtitleTries(ctx, task.Part)
	if err != nil {
		return err
	}
	want := subtitles.Want{Language: "en"}
	offers, err := f.Shop.Search(ctx, *item, task.Part, want)
	if err != nil {
		return err
	}
	offers = slices.DeleteFunc(offers, func(c subtitles.Candidate) bool {
		return c.Forced || tried[c.Handle] || (c.Language != "" && c.Language != "en")
	})
	preferSameSource(offers, task.Part.Path)

	if len(offers) == 0 {
		return f.DB.SubtitleTried(ctx, task.Part, "", time.Now())
	}

	// Listened to before anything is downloaded: a video that cannot be heard
	// can choose nothing.
	heard, err := f.Ear.Listen(ctx, task.Part.Path, task.Duration)
	if err != nil {
		return err
	}
	if len(heard) < 2 {
		return f.DB.SubtitleTried(ctx, task.Part, "", time.Now())
	}

	for _, offer := range offers[:min(len(offers), triesPerVideo)] {
		text, name, err := f.Shop.Look(ctx, task.Part, offer.Handle)
		if err != nil {
			return err
		}
		result.Downloads++
		timing := Align(heard, SpokenCues(text))
		if timing.Verdict != domain.TimingRight && timing.Verdict != domain.TimingWrong {
			if err := f.DB.SubtitleTried(ctx, task.Part, offer.Handle, time.Now()); err != nil {
				return err
			}
			continue
		}

		want.HearingImpaired = offer.HearingImpaired
		saved, err := f.Shop.Keep(ctx, *item, task.Part, text, name, want)
		if err != nil {
			return err
		}
		info, err := os.Stat(saved.Path)
		if err != nil {
			return err
		}
		timing.Size, timing.ModifiedAt = info.Size(), info.ModTime()
		if err := f.DB.SaveTiming(ctx, task.Part, saved.Path, timing); err != nil {
			return err
		}
		result.Replaced++
		f.logger().Info("found a subtitle that matches", "path", saved.Path,
			"speed", timing.Speed, "delay", timing.Delay.String())
		return nil
	}
	if len(offers) <= triesPerVideo {
		return f.DB.SubtitleTried(ctx, task.Part, "", time.Now())
	}
	return nil
}

// sources are what a release was made from, as its name says it. Two cuts of
// a film most often differ along these lines.
var sources = [][]string{
	{"bluray", "blu-ray", "bdrip", "brrip", "remux"},
	{"webrip", "web-dl", "webdl", "web.", "amzn", "nf."},
	{"hdtv", "pdtv", "tvrip"},
	{"dvdrip", "dvd"},
}

func sourceOf(name string) int {
	name = strings.ToLower(name)
	for i, words := range sources {
		for _, word := range words {
			if strings.Contains(name, word) {
				return i
			}
		}
	}
	return -1
}

// preferSameSource puts the subtitles made for the same kind of release
// first, after any made for this very file, and leaves the order otherwise.
func preferSameSource(offers []subtitles.Candidate, path string) {
	source := sourceOf(filepath.Base(path))
	rank := func(c subtitles.Candidate) int {
		switch {
		case c.Exact:
			return 0
		case source >= 0 && sourceOf(c.Release+" "+c.Name) == source:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(offers, func(a, b subtitles.Candidate) int { return rank(a) - rank(b) })
}

func (f *Finder) logger() *slog.Logger {
	if f.Log != nil {
		return f.Log
	}
	return slog.Default()
}
