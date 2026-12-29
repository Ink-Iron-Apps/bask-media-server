package subsync

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/opensubtitles"
	"github.com/inknironapps/bask-media-server/internal/store"
	"github.com/inknironapps/bask-media-server/internal/subtitles"
)

// counter is a shop with a few subtitles and a day's allowance. Keeping one
// is the real thing.
type counter struct {
	*subtitles.Fetcher
	offers    []subtitles.Candidate
	text      map[string]string
	allowance int
	searched  int
	looked    []string
}

func (c *counter) On(context.Context) bool { return true }

func (c *counter) Search(context.Context, domain.Item, domain.Part, subtitles.Want) ([]subtitles.Candidate, error) {
	c.searched++
	return append([]subtitles.Candidate(nil), c.offers...), nil
}

func (c *counter) Look(_ context.Context, _ domain.Part, handle string) ([]byte, string, error) {
	if c.allowance == 0 {
		return nil, "", opensubtitles.ErrQuota
	}
	c.allowance--
	c.looked = append(c.looked, handle)
	return []byte(c.text[handle]), handle + ".srt", nil
}

func TestAnotherSubtitleIsKeptOnlyWhereItFits(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "bms.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	spoken := script(1)
	video := filepath.Join(dir, "Film (2020) Bluray-1080p.mkv")
	old := filepath.Join(dir, "Film (2020) Bluray-1080p.en.srt")
	unrelated := srt(script(99))
	for path, body := range map[string]string{video: "film", old: unrelated} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	item, part := addFilm(t, db, dir, video)
	if err := db.ReplaceSubtitles(ctx, item, part, []domain.Subtitle{
		{External: true, StreamIndex: -1, Path: old, Codec: "subrip", Language: "eng"},
	}); err != nil {
		t.Fatal(err)
	}
	ears := &ear{heard: film(spoken)}
	waiting := func(when time.Time) int {
		t.Helper()
		n, err := db.MismatchedCount(ctx, when)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := waiting(time.Now()); n != 0 {
		t.Fatalf("%d videos to do before anything was listened to", n)
	}
	if _, err := (&Checker{DB: db, Ear: ears}).Run(ctx); err != nil {
		t.Fatal(err)
	}
	if n := waiting(time.Now()); n != 1 {
		t.Fatalf("%d videos to do, want the one film", n)
	}

	shop := &counter{
		Fetcher: &subtitles.Fetcher{DB: db},
		offers: []subtitles.Candidate{
			{Handle: "popular", Language: "en", Release: "Film.2020.WEBRip"},
			{Handle: "foreign parts", Language: "en", Forced: true},
			{Handle: "same source", Language: "en", Release: "Film.2020.1080p.BluRay"},
			{Handle: "fits", Language: "en", Release: "Film.2020.HDTV"},
		},
		text: map[string]string{
			"popular": srt(script(7)), "same source": srt(script(8)),
			"fits": srt(moved(spoken, 1, 5*time.Second)),
		},
		allowance: 1,
	}
	finder := &Finder{DB: db, Ear: ears, Shop: shop}
	run := func() Found {
		t.Helper()
		result, err := finder.Run(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}

	// The first day has one download, and it does not fit.
	if got := run(); !got.OutOfDownloads || got.Downloads != 1 || got.Replaced != 0 {
		t.Errorf("first day: %+v", got)
	}
	if len(shop.looked) != 1 || shop.looked[0] != "same source" {
		t.Errorf("tried %v first, want the one made from the same source", shop.looked)
	}
	if files, _ := filepath.Glob(filepath.Join(dir, "*.srt")); len(files) != 1 {
		t.Errorf("a subtitle that does not fit was kept: %v", files)
	}

	// The next day carries on rather than starting over.
	shop.allowance, shop.looked = 10, nil
	if got := run(); got.Replaced != 1 || got.Downloads != 2 {
		t.Errorf("second day: %+v, tried %v", got, shop.looked)
	}
	if body, err := os.ReadFile(old); err != nil || string(body) != unrelated {
		t.Errorf("the old subtitle was touched (%v)", err)
	}
	subs, err := db.Subtitles(ctx, []int64{item})
	if err != nil {
		t.Fatal(err)
	}
	var fits int
	for _, sub := range subs[item] {
		if sub.Path != old && sub.Timing.Corrects() {
			fits++
		}
	}
	if fits != 1 || len(subs[item]) != 2 {
		t.Errorf("subtitles afterwards: %+v", subs[item])
	}
	if n := waiting(time.Now()); n != 0 {
		t.Errorf("%d videos still to do", n)
	}
}

// A film nobody has a matching subtitle for is not asked about every day.
func TestAVideoWithNothingOnOfferIsLeftForAMonth(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "bms.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	video, old := filepath.Join(dir, "Film (2020).mkv"), filepath.Join(dir, "Film (2020).en.srt")
	for path, body := range map[string]string{video: "film", old: srt(script(99))} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	item, part := addFilm(t, db, dir, video)
	if err := db.ReplaceSubtitles(ctx, item, part, []domain.Subtitle{
		{External: true, StreamIndex: -1, Path: old, Codec: "subrip", Language: "eng"},
	}); err != nil {
		t.Fatal(err)
	}
	ears := &ear{heard: film(script(1))}
	if _, err := (&Checker{DB: db, Ear: ears}).Run(ctx); err != nil {
		t.Fatal(err)
	}

	shop := &counter{Fetcher: &subtitles.Fetcher{DB: db}, allowance: 10}
	for range 2 {
		if _, err := (&Finder{DB: db, Ear: ears, Shop: shop}).Run(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if shop.searched != 1 {
		t.Errorf("searched %d times, want once", shop.searched)
	}
	if n, err := db.MismatchedCount(ctx, time.Now().Add(31*24*time.Hour)); err != nil || n != 1 {
		t.Errorf("a month later %d videos to do (%v), want 1", n, err)
	}
}
