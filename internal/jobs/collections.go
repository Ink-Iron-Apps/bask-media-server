package jobs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/metadata/wikidata"
	"github.com/inknironapps/bask-media-server/internal/store"
)

// Grouper says which series and universes titles belong to.
type Grouper interface {
	Groups(ctx context.Context, titles []wikidata.Title) ([]wikidata.Group, error)
}

// shelf is a collection worth having: at least two titles of the library.
type shelf struct {
	source string
	title  string
	items  []int64
}

// collections makes a collection of each film series and each universe the
// library holds two or more titles of, and keeps the ones it made in step.
//
// What somebody arranged by hand always wins. A collection of theirs with
// the same name or the same films stands in for the one this would make, one
// they deleted stays deleted, and one they edited is left as they left it.
func (r *Runner) collections(ctx context.Context, rep report) error {
	titles, err := r.DB.IdentifiedTitles(ctx)
	if err != nil {
		return err
	}
	rep("asking Wikidata", 0, 0)
	ask := make([]wikidata.Title, 0, len(titles))
	for _, one := range titles {
		ask = append(ask, wikidata.Title{ID: one.ProviderID, Show: one.Kind == domain.KindShow})
	}
	slices.SortFunc(ask, func(a, b wikidata.Title) int { return strings.Compare(a.ID, b.ID) })
	groups, err := r.Groups.Groups(ctx, slices.Compact(ask))
	if err != nil {
		return err
	}
	wanted := shelves(groups, titles)

	notes, err := r.DB.FoundCollections(ctx)
	if err != nil {
		return err
	}
	if len(groups) == 0 && len(notes) > 0 {
		// Far likelier a fault over there than every series having ended.
		return errors.New("Wikidata knew of no series at all, so nothing was changed")
	}
	existing, err := r.DB.EveryCollection(ctx)
	if err != nil {
		return err
	}
	contents, err := r.DB.HandPicked(ctx)
	if err != nil {
		return err
	}

	noted := map[string]store.FoundCollection{}
	ours := map[int64]bool{}
	for _, note := range notes {
		noted[note.Source] = note
		ours[note.CollectionID] = !note.Kept
	}
	isWanted := map[string]bool{}
	for _, one := range wanted {
		isWanted[one.source] = true
	}

	// Going before coming, so a name a stale one holds is free again.
	var made, removed int
	for _, note := range notes {
		if note.Kept || note.CollectionID == 0 || isWanted[note.Source] {
			continue
		}
		if err := r.DB.DeleteCollection(ctx, note.CollectionID); err != nil {
			return err
		}
		if err := r.DB.ForgetFoundCollection(ctx, note.Source); err != nil {
			return err
		}
		removed++
	}

	names, sets := map[string]bool{}, map[string]bool{}
	titleOf := map[int64]domain.Collection{}
	for _, collection := range existing {
		titleOf[collection.ID] = collection
		if !ours[collection.ID] {
			names[bareName(collection.Title)] = true
			sets[sameSet(contents[collection.ID])] = true
		}
	}
	for i, one := range wanted {
		if err := ctx.Err(); err != nil {
			return err
		}
		rep(one.title, i, len(wanted))
		note, known := noted[one.source]
		if known && (note.Kept || note.CollectionID == 0) {
			continue
		}
		id := note.CollectionID
		if !known {
			if names[bareName(one.title)] || sets[sameSet(one.items)] {
				continue
			}
			collection, err := r.DB.CreateCollection(ctx, one.title, "")
			if err != nil {
				return err
			}
			id = collection.ID
			if err := r.DB.NoteFoundCollection(ctx, one.source, id); err != nil {
				return err
			}
			made++
		} else if had := titleOf[id]; had.Title != one.title && !names[bareName(one.title)] {
			// Known by another name over there now, or by a plainer one here.
			if err := r.DB.UpdateCollection(ctx, id, one.title, had.Summary); err != nil {
				return err
			}
		}
		if !slices.Equal(contents[id], one.items) {
			if err := r.DB.SetCollectionItems(ctx, id, one.items); err != nil {
				return err
			}
		}
	}
	rep("putting universes in order", len(wanted), len(wanted))
	if err := r.timelines(ctx, wanted, titles); err != nil {
		return err
	}
	rep(fmt.Sprintf("%d made, %d removed", made, removed), len(wanted), len(wanted))
	return nil
}

// shelves turns what the source said into the collections worth having.
func shelves(groups []wikidata.Group, titles []store.Identified) []shelf {
	have := map[wikidata.Title][]store.Identified{}
	for _, one := range titles {
		key := wikidata.Title{ID: one.ProviderID, Show: one.Kind == domain.KindShow}
		have[key] = append(have[key], one)
	}
	// The series first, so where a series and a universe share a name or
	// their films the collection is known by the series.
	groups = slices.Clone(groups)
	slices.SortFunc(groups, func(a, b wikidata.Group) int {
		return cmp.Or(byBool(a.Universe, b.Universe), cmp.Compare(len(a.Name), len(b.Name)), cmp.Compare(a.ID, b.ID))
	})

	type entry struct {
		store.Identified
		order float64
	}
	type gathered struct {
		shelf
		universe bool
		entries  map[int64]entry
	}
	byName := map[string]*gathered{}
	var all []*gathered
	for _, group := range groups {
		// One name is one collection: Star Wars the series and Star Wars
		// the universe are a single shelf holding both.
		into := byName[bareName(group.Name)]
		if into == nil {
			into = &gathered{shelf: shelf{source: group.ID, title: plainName(group.Name)}, entries: map[int64]entry{}}
			byName[bareName(group.Name)] = into
			all = append(all, into)
		}
		into.universe = into.universe || group.Universe
		for _, member := range group.Members {
			for _, item := range have[member.Title] {
				if known, ok := into.entries[item.ID]; !ok || math.IsInf(known.order, 1) {
					into.entries[item.ID] = entry{item, member.Order}
				}
			}
		}
	}

	var out []shelf
	seen := map[string]bool{}
	for _, one := range all {
		entries := make([]entry, 0, len(one.entries))
		distinct := map[wikidata.Title]bool{}
		for _, item := range one.entries {
			entries = append(entries, item)
			distinct[wikidata.Title{ID: item.ProviderID, Show: item.Kind == domain.KindShow}] = true
		}
		// Two copies of one film are not a series.
		if len(distinct) < 2 {
			continue
		}
		slices.SortFunc(entries, func(a, b entry) int {
			// A universe is watched as it came out; the numbers in it are
			// those of whichever series each film happened to be in.
			if !one.universe && a.order != b.order && !(math.IsInf(a.order, 1) && math.IsInf(b.order, 1)) {
				return cmp.Compare(a.order, b.order)
			}
			return cmp.Or(cmp.Compare(a.Year, b.Year), cmp.Compare(a.SortTitle, b.SortTitle), cmp.Compare(a.ID, b.ID))
		})
		for _, item := range entries {
			one.items = append(one.items, item.ID)
		}
		if set := sameSet(one.items); !seen[set] {
			seen[set] = true
			out = append(out, one.shelf)
		}
	}
	slices.SortFunc(out, func(a, b shelf) int { return cmp.Compare(store.SortTitle(a.title), store.SortTitle(b.title)) })
	return out
}

// kindWords are the endings of a name that only say what sort of thing it is.
// The longer ones first, since only one comes off.
var kindWords = []string{" collection", " film series", " feature films", " feature film", " franchise", " in film", " series", " films"}

// plainName is a name without such an ending: a shelf of films called Batman
// need not say it is Batman in film.
func plainName(title string) string {
	title = strings.TrimSpace(title)
	for _, word := range kindWords {
		if at := len(title) - len(word); at > 0 && strings.EqualFold(title[at:], word) {
			return title[:at]
		}
	}
	return title
}

// bareName is a name to compare by, so "Thor" and "Thor Collection" are the
// same thing.
func bareName(title string) string {
	return store.SortTitle(strings.ToLower(plainName(title)))
}

// sameSet is equal for two lists of the same items in any order.
func sameSet(items []int64) string {
	sorted := slices.Clone(items)
	slices.Sort(sorted)
	return fmt.Sprint(sorted)
}

func byBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case b:
		return -1
	}
	return 1
}
