package store_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/store"
)

func TestAnEpisodeKeepsItsPlaceWhenItsNameIsReadBetter(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "bms.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	section, err := db.CreateSection(ctx, "TV", domain.SectionShows, []string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	add := func(path, title string, number int) {
		t.Helper()
		w := db.NewWriter(100)
		if err := w.AddAll(ctx, []store.Found{{SectionID: section.ID, Kind: domain.KindEpisode, Path: path,
			Show: "Arrow", SeasonNum: 1, EpisodeNum: number, Title: title}}); err != nil {
			t.Fatal(err)
		}
	}
	add("a.mkv", "Pilot 1080p", 1)
	add("b.mkv", "Pilot 720p", 1)
	add("c.mkv", "Corrected 720p", 2)
	list := func() []domain.Item {
		t.Helper()
		items, _, err := db.Inside(ctx, store.Nested{Section: section.ID, Kind: domain.KindEpisode})
		if err != nil {
			t.Fatal(err)
		}
		return items
	}
	before := list()
	fixed := "By hand"
	if err := db.EditItem(ctx, before[2].ID, store.Edit{Title: &fixed}); err != nil {
		t.Fatal(err)
	}

	names := map[string]string{"a.mkv": "Pilot", "b.mkv": "Pilot", "c.mkv": "Corrected"}
	read := func(path string, _ int) string { return names[path] }
	if n, err := db.RenameScanned(ctx, section.ID, read); err != nil || n != 2 {
		t.Fatalf("renamed %d, %v", n, err)
	}
	for path, title := range names {
		add(path, title, map[string]int{"a.mkv": 1, "b.mkv": 1, "c.mkv": 2}[path])
	}
	if _, err := db.PrunePaths(ctx, section.ID, map[string]struct{}{"a.mkv": {}, "b.mkv": {}, "c.mkv": {}}); err != nil {
		t.Fatal(err)
	}
	after := list()
	if len(after) != 2 || after[0].ID != before[0].ID || after[0].Title != "Pilot" ||
		after[1].ID != before[2].ID || after[1].Title != "By hand" {
		t.Fatalf("after: %+v", after)
	}

	for _, item := range after {
		if err := db.SetTitle(ctx, item, "The Proper One", 0); err != nil {
			t.Fatal(err)
		}
	}
	if after = list(); after[0].Title != "The Proper One" || after[1].Title != "By hand" {
		t.Errorf("titles are %q and %q", after[0].Title, after[1].Title)
	}
	if n, err := db.RenameScanned(ctx, section.ID, read); err != nil || n != 0 {
		t.Errorf("a second look renamed %d, %v", n, err)
	}
}
