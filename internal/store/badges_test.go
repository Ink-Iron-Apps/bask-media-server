package store_test

import (
	"slices"
	"testing"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/store"
)

func TestBadgesPromiseOnlyWhatEveryEpisodeHas(t *testing.T) {
	db, ctx := open(t)
	films, err := db.CreateSection(ctx, "Films", domain.SectionMovies, []string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	shows, err := db.CreateSection(ctx, "Shows", domain.SectionShows, []string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	picture := func(width, height int, transfer string) domain.Stream {
		return domain.Stream{Video: true, Codec: "hevc", Width: width, Height: height, ColorTransfer: transfer}
	}
	atmos := domain.Stream{Index: 1, Codec: "truehd", Profile: "Dolby TrueHD + Dolby Atmos"}
	writer := db.NewWriter(10)
	for _, found := range []store.Found{
		{SectionID: films.ID, Kind: domain.KindMovie, Title: "Dune", Year: 2021, Path: "/f/dune.mkv",
			Streams: []domain.Stream{picture(3840, 1600, "smpte2084"), atmos}},
		{SectionID: shows.ID, Kind: domain.KindEpisode, Show: "Silo", SeasonNum: 1, EpisodeNum: 1, Title: "One", Path: "/s/1.mkv",
			Streams: []domain.Stream{picture(3840, 2160, "smpte2084"), atmos}},
		{SectionID: shows.ID, Kind: domain.KindEpisode, Show: "Silo", SeasonNum: 1, EpisodeNum: 2, Title: "Two", Path: "/s/2.mkv",
			Streams: []domain.Stream{picture(1920, 800, ""), atmos}},
	} {
		found.Container, found.Size = "mkv", 1
		if err := writer.Add(ctx, found); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	first := func(section int64, kind domain.Kind) *domain.Item {
		t.Helper()
		items, _, err := db.SectionItems(ctx, section, kind, store.Page{Size: 5})
		if err != nil || len(items) == 0 {
			t.Fatalf("no %s: %v", kind, err)
		}
		return &items[0]
	}
	film, show := first(films.ID, domain.KindMovie), first(shows.ID, domain.KindShow)

	if got, err := db.Badges(ctx, film); err != nil || got != nil {
		t.Fatalf("a library that never asked has badges %v, %v", got, err)
	}
	for _, section := range []int64{films.ID, shows.ID} {
		if err := db.SetSectionSettings(ctx, section, domain.SectionSettings{Badges: true}); err != nil {
			t.Fatal(err)
		}
	}
	for _, check := range []struct {
		item *domain.Item
		want []string
	}{
		{film, []string{"4K", "HDR", "Atmos"}},
		{show, []string{"1080p", "Atmos"}},
	} {
		got, err := db.Badges(ctx, check.item)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, check.want) {
			t.Errorf("%s: badges = %v, want %v", check.item.Title, got, check.want)
		}
	}
}
