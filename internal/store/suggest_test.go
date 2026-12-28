package store_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/store"
)

func TestSuggestionsAreShelvesTheLibraryCanFill(t *testing.T) {
	r := newRuled(t)
	if got, err := r.db.SuggestedCollections(r.ctx); err != nil || len(got) != 1 || got[0].Title != "Recently added" {
		t.Fatalf("a small library with no casts is offered %+v (%v)", got, err)
	}

	writer := r.db.NewWriter(10)
	for i := range 5 {
		if err := writer.Add(r.ctx, store.Found{
			SectionID: r.films, Kind: domain.KindMovie, Title: fmt.Sprintf("Part %d", i), Year: 2000 + i,
			Path: fmt.Sprintf("/films/part-%d.mkv", i), Container: "mkv", Size: 1,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Commit(r.ctx); err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		id := r.find(t, r.films, domain.KindMovie, fmt.Sprintf("Part %d", i))
		if err := r.db.SetCredits(r.ctx, id, []store.Credit{
			{Credit: domain.Credit{Name: "Star", Role: domain.CreditActor}},
			{Credit: domain.Credit{Name: "Extra", Role: domain.CreditActor}, Position: 15},
		}); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if err := r.db.SetAired(r.ctx, id, time.Now().AddDate(0, 0, -20)); err != nil {
				t.Fatal(err)
			}
		}
		if i == 1 {
			if err := r.db.SetAired(r.ctx, id, time.Now().AddDate(0, 1, 0)); err != nil {
				t.Fatal(err)
			}
		}
	}

	got, err := r.db.SuggestedCollections(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	held := map[string]int{}
	for _, one := range got {
		held[one.Title] = one.Held
	}
	if len(held) != 3 || held["Star"] != 5 || held["New releases"] != 1 {
		t.Errorf("offered %v", held)
	}
	for _, one := range got {
		r.smart(t, one.Title, one.Rules)
	}
	if again, err := r.db.SuggestedCollections(r.ctx); err != nil || len(again) != 0 {
		t.Errorf("what is already here was offered again: %+v (%v)", again, err)
	}
}
