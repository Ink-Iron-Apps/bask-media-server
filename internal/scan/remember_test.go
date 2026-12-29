package scan

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/ffprobe"
	"github.com/inknironapps/bask-media-server/internal/store"
)

type counting struct{ opened atomic.Int32 }

func (c *counting) Probe(context.Context, string) (ffprobe.Info, error) {
	c.opened.Add(1)
	return ffprobe.Info{
		Duration: 90 * time.Minute,
		Chapters: []domain.Chapter{{Title: "One", End: time.Minute}},
		Streams:  []ffprobe.Stream{{Type: "video", Codec: "hevc", Width: 1920, Height: 1080}},
	}, nil
}

// A library is scanned several times a day. Only what is new or changed may
// be opened, and what is remembered has to say what the file said.
func TestAScanOpensOnlyNewAndChangedFiles(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	first := filepath.Join(root, "Heat (1995).mkv")
	second := filepath.Join(root, "Ronin (1998).mkv")
	for _, path := range []string{first, second} {
		if err := os.WriteFile(path, []byte("film"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "bms.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	section, err := db.CreateSection(ctx, "Films", domain.SectionMovies, []string{root})
	if err != nil {
		t.Fatal(err)
	}

	prober := &counting{}
	scanner := &Scanner{DB: db, Prober: prober}
	scan := func(want int32, why string) {
		t.Helper()
		prober.opened.Store(0)
		if _, err := scanner.Section(ctx, *section); err != nil {
			t.Fatal(err)
		}
		if got := prober.opened.Load(); got != want {
			t.Errorf("%s: opened %d files, want %d", why, got, want)
		}
		var lasting int
		if err := db.SQL().QueryRowContext(ctx,
			`SELECT COUNT(*) FROM items WHERE kind = 'movie' AND duration_ms = 5400000`).Scan(&lasting); err != nil {
			t.Fatal(err)
		}
		if lasting != 2 {
			t.Errorf("%s: %d films know how long they are, want 2", why, lasting)
		}
	}
	scan(2, "a first scan")
	scan(0, "nothing changed")

	if err := os.WriteFile(second, []byte("a better copy"), 0o644); err != nil {
		t.Fatal(err)
	}
	scan(1, "one file replaced")

	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	if _, err := scanner.Section(ctx, *section); err != nil {
		t.Fatal(err)
	}
	var kept int
	if err := db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM probes`).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept != 1 {
		t.Errorf("%d files remembered after one was deleted, want 1", kept)
	}
}
