package jobs_test

import (
	"context"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/jobs"
	"github.com/inknironapps/bask-media-server/internal/metadata/wikidata"
	"github.com/inknironapps/bask-media-server/internal/store"
)

type fakeGroups []wikidata.Group

func (f *fakeGroups) Groups(context.Context, []wikidata.Title) ([]wikidata.Group, error) {
	return *f, nil
}

func group(id, name string, universe bool, films ...string) wikidata.Group {
	g := wikidata.Group{ID: id, Name: name, Universe: universe}
	for i, film := range films {
		order := float64(i + 1)
		if universe {
			order = math.Inf(1)
		}
		g.Members = append(g.Members, wikidata.Member{Title: wikidata.Title{ID: film}, Order: order})
	}
	return g
}

func TestCollectionsAreGatheredAndLeftAloneOnceTouched(t *testing.T) {
	db, runner, section, ctx := scheduled(t)
	writer := db.NewWriter(10)
	for title, year := range map[string]int{"Thor": 2011, "Thor Two": 2013, "Iron Man": 2008, "Alien": 1979, "Aliens": 1986} {
		if err := writer.Add(ctx, store.Found{
			SectionID: section, Kind: domain.KindMovie, Title: title, Year: year,
			Path: "/films/" + title + ".mkv", Container: "mkv", Size: 1,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	items, _, err := db.SectionItems(ctx, section, domain.KindMovie, store.Page{Size: 50})
	if err != nil {
		t.Fatal(err)
	}
	tmdb := map[string]string{"Thor": "1", "Thor Two": "2", "Iron Man": "3", "Alien": "4", "Aliens": "5"}
	ids := map[string]int64{}
	for _, item := range items {
		ids[item.Title] = item.ID
		if err := db.SaveMetadata(ctx, item.ID, tmdb[item.Title], "", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	// Theirs already, under the name a person or Kometa would give it.
	byHand, err := db.CreateCollection(ctx, "Alien Collection", "")
	if err != nil {
		t.Fatal(err)
	}

	source := &fakeGroups{
		group("Q1", "Thor", false, "2", "1"),
		group("Q2", "Marvel", true, "1", "2", "3"),
		// The same films under a longer name, which is no second shelf and
		// does not reorder the first, and a series of one.
		group("Q3", "Thor in film", false, "1", "2"),
		group("Q4", "Iron Man", false, "3", "999"),
		group("Q5", "Alien", false, "4", "5"),
	}
	runner.Groups = source
	run := func() {
		t.Helper()
		if _, err := runner.Start(ctx, jobs.KindCollections, 0); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(10 * time.Second)
		for runner.Jobs()[0].Running() {
			if time.Now().After(deadline) {
				t.Fatal("the pass never ended")
			}
			time.Sleep(5 * time.Millisecond)
		}
		if job := runner.Jobs()[0]; job.State != jobs.StateDone {
			t.Fatalf("the pass ended %s: %s", job.State, job.Error)
		}
	}
	held := func() map[string][]int64 {
		t.Helper()
		all, err := db.EveryCollection(ctx)
		if err != nil {
			t.Fatal(err)
		}
		contents, err := db.HandPicked(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string][]int64{}
		for _, one := range all {
			out[one.Title] = contents[one.ID]
		}
		return out
	}

	run()
	got := held()
	if len(got) != 3 || len(got["Alien Collection"]) != 0 {
		t.Fatalf("collections = %v", got)
	}
	if want := []int64{ids["Thor Two"], ids["Thor"]}; !slices.Equal(got["Thor"], want) {
		t.Errorf("Thor = %v, want the order of the series, %v", got["Thor"], want)
	}
	if want := []int64{ids["Iron Man"], ids["Thor"], ids["Thor Two"]}; !slices.Equal(got["Marvel"], want) {
		t.Errorf("Marvel = %v, want the order of release, %v", got["Marvel"], want)
	}

	// Changed by hand, it is theirs. Deleted, it stays that way.
	all, _ := db.EveryCollection(ctx)
	for _, one := range all {
		switch one.Title {
		case "Thor":
			if err := db.KeepCollection(ctx, one.ID); err != nil {
				t.Fatal(err)
			}
			if err := db.SetCollectionItems(ctx, one.ID, []int64{ids["Thor"]}); err != nil {
				t.Fatal(err)
			}
		case "Marvel":
			if err := db.DeleteCollection(ctx, one.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Once their own is gone, the one it stood in for can be made.
	if err := db.DeleteCollection(ctx, byHand.ID); err != nil {
		t.Fatal(err)
	}
	run()
	got = held()
	if len(got) != 2 || len(got["Thor"]) != 1 || len(got["Alien"]) != 2 {
		t.Fatalf("after changes by hand, collections = %v", got)
	}

	// A series that is no longer one goes; what somebody kept does not.
	*source = fakeGroups{group("Q6", "Something", false, "4", "998")}
	run()
	if got = held(); len(got) != 1 || len(got["Thor"]) != 1 {
		t.Fatalf("after the series went, collections = %v", got)
	}
}
