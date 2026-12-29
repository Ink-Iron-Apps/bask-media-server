package jobs_test

import (
	"context"
	"math"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/jobs"
	"github.com/inknironapps/bask-media-server/internal/metadata/trakt"
	"github.com/inknironapps/bask-media-server/internal/metadata/wikidata"
	"github.com/inknironapps/bask-media-server/internal/store"
)

type fakeStories []trakt.Entry

func (f *fakeStories) List(context.Context, string) (string, []trakt.Entry, error) {
	return "In story order", *f, nil
}

func TestTimelinesMixFilmsAndEpisodesAndPlaylistsFollowThem(t *testing.T) {
	db, runner, films, ctx := scheduled(t)
	shows, err := db.CreateSection(ctx, "Shows", domain.SectionShows, []string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	day := func(s string) time.Time {
		at, err := time.Parse(time.DateOnly, s)
		must(err)
		return at
	}
	names := map[int64]string{}
	add := func(kind domain.Kind, title string, episode int) {
		t.Helper()
		writer := db.NewWriter(1)
		found := store.Found{SectionID: films, Kind: kind, Title: title, Year: 2000, Path: "/" + title + ".mkv", Container: "mkv", Size: 1}
		if kind == domain.KindEpisode {
			found.SectionID, found.Show, found.ShowYear, found.SeasonNum, found.EpisodeNum = shows.ID, "Trek", 2001, 1, episode
		}
		must(writer.Add(ctx, found))
		must(writer.Commit(ctx))
	}
	add(domain.KindMovie, "First Film", 0)
	add(domain.KindMovie, "Second Film", 0)
	add(domain.KindMovie, "Unrelated", 0)
	for i := 1; i <= 3; i++ {
		add(domain.KindEpisode, "E"+strconv.Itoa(i), i)
	}
	list, _, err := db.SectionItems(ctx, films, domain.KindMovie, store.Page{})
	must(err)
	for _, film := range list {
		id, aired := map[string]string{"First Film": "1", "Second Film": "2", "Unrelated": "3"}[film.Title], "2001-01-01"
		if film.Title == "Second Film" {
			aired = "2001-01-20"
		}
		must(db.SaveMetadata(ctx, film.ID, id, "", "", ""))
		must(db.SetAired(ctx, film.ID, day(aired)))
		names[film.ID] = film.Title
	}
	series, _, err := db.SectionItems(ctx, shows.ID, domain.KindShow, store.Page{})
	must(err)
	// The same number as a film, which is a different thing entirely.
	must(db.SaveMetadata(ctx, series[0].ID, "1", "", "", ""))
	seasons, _, err := db.Children(ctx, series[0].ID, store.Page{})
	must(err)
	learn := func() {
		t.Helper()
		episodes, err := db.EpisodesWithParts(ctx, seasons[0].ID)
		must(err)
		for _, one := range episodes {
			names[one.ID] = one.Title
			// The second has no date, and belongs with the first.
			if at := map[int]string{1: "2001-01-10", 3: "2001-02-01", 4: "2001-02-08"}[one.Index]; at != "" {
				must(db.SetAired(ctx, one.ID, day(at)))
			}
		}
	}
	learn()

	universe := group("Q1", "Trek franchise", true, "1", "2")
	universe.Members = append(universe.Members, wikidata.Member{Title: wikidata.Title{ID: "1", Show: true}, Order: math.Inf(1)})
	runner.Groups = &fakeGroups{universe, group("Q2", "Only Films", false, "2", "3")}
	run := func() {
		t.Helper()
		_, err := runner.Start(ctx, jobs.KindCollections, 0)
		must(err)
		for deadline := time.Now().Add(10 * time.Second); runner.Jobs()[0].Running(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("the pass never ended")
			}
		}
		if job := runner.Jobs()[0]; job.State != jobs.StateDone {
			t.Fatalf("the pass ended %s: %s", job.State, job.Error)
		}
	}
	run()

	user, err := db.CreateUser(ctx, "sam", false)
	must(err)
	all, err := db.Timelines(ctx, user.ID)
	must(err)
	if len(all) != 1 || all[0].Title != "Trek in release order" || all[0].Held != 5 || all[0].PlaylistID != 0 {
		t.Fatalf("timelines = %+v", all)
	}
	made, err := db.PlaylistFromTimeline(ctx, user.ID, all[0].ID)
	must(err)
	again, err := db.PlaylistFromTimeline(ctx, user.ID, all[0].ID)
	must(err)
	if again.ID != made.ID {
		t.Fatal("taking it twice made two")
	}
	holds := func(id int64) (titles []string, entries []domain.PlaylistEntry) {
		t.Helper()
		entries, _, err := db.PlaylistEntries(ctx, user.ID, id, store.Page{})
		must(err)
		for _, one := range entries {
			titles = append(titles, names[one.Item.ID])
		}
		return titles, entries
	}
	before, first := holds(made.ID)
	if want := []string{"First Film", "E1", "E2", "Second Film", "E3"}; !slices.Equal(before, want) {
		t.Fatalf("release order = %v, want %v", before, want)
	}

	// A new episode joins the playlist, and what was there keeps its entry.
	add(domain.KindEpisode, "E4", 4)
	learn()
	run()
	after, entries := holds(made.ID)
	if want := append(slices.Clone(before), "E4"); !slices.Equal(after, want) || entries[3].ID != first[3].ID {
		t.Fatalf("after a new episode = %v, want %v", after, want)
	}

	// Changed by hand, it is theirs.
	_, err = db.RemoveFromPlaylist(ctx, user.ID, made.ID, []int64{entries[0].ID})
	must(err)
	run()
	if left, _ := holds(made.ID); !slices.Equal(left, after[1:]) {
		t.Fatalf("a changed playlist became %v", left)
	}

	// A story, in the order somebody gave it.
	one, two := 1, 2
	runner.Stories = &fakeStories{
		{ID: "2", Name: "Second Film"}, {Show: true, ID: "1", Season: &one, Episode: &two, Name: "Trek S01E02"},
		{ID: "77", Name: "Lost Film"}, {Show: true, ID: "1", Season: &two, Name: "Trek season 2"}, {Show: true, ID: "1", Name: "Trek"},
	}
	id, err := runner.AddStory(ctx, "https://trakt.tv/users/sam/lists/trek")
	must(err)
	story, err := db.PlaylistFromTimeline(ctx, user.ID, id)
	must(err)
	if got, _ := holds(story.ID); !slices.Equal(got, []string{"Second Film", "E2", "E1", "E2", "E3", "E4"}) {
		t.Fatalf("story order = %v", got)
	}
	all, err = db.Timelines(ctx, user.ID)
	must(err)
	if at := slices.IndexFunc(all, func(l store.Timeline) bool { return l.Story }); at < 0 ||
		!slices.Equal(all[at].Missing, []string{"Lost Film", "Trek season 2"}) {
		t.Fatalf("missing = %+v", all)
	}

	// Somebody allowed only the films is offered, and given, only those.
	child, err := db.CreateUser(ctx, "kid", false)
	must(err)
	narrow := db.Visible([]int64{films}).Viewer(child.ID)
	theirs, err := narrow.PlaylistFromTimeline(ctx, child.ID, id)
	must(err)
	if theirs.Entries != 1 {
		t.Fatalf("a narrowed account was given %d", theirs.Entries)
	}

	// Taking the timeline away leaves the playlists.
	must(db.DeleteTimeline(ctx, id))
	if got, _ := holds(story.ID); len(got) != 6 {
		t.Fatalf("the playlist went with it: %v", got)
	}
}
