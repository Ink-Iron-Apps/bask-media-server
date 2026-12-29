package jobs

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/metadata/trakt"
	"github.com/inknironapps/bask-media-server/internal/store"
)

// Lister reads a list somebody arranged. [trakt.Client] is one.
type Lister interface {
	List(ctx context.Context, path string) (string, []trakt.Entry, error)
}

const (
	releaseSource = "wikidata:"
	storySource   = "trakt:"
)

// place is what makes two files the same film or episode.
type place struct {
	show            bool
	provider        string
	season, episode int
}

func placeOf(one store.Moment) place {
	return place{one.Kind == domain.KindEpisode, one.ProviderID, one.Season, one.Episode}
}

// timelines brings every timeline and the playlists made from them up to
// date: the ones in order of release from what the collections pass has just
// learned, and the arranged ones from their lists.
func (r *Runner) timelines(ctx context.Context, wanted []shelf, titles []store.Identified) error {
	moments, err := r.DB.Moments(ctx)
	if err != nil {
		return err
	}
	had, err := r.DB.Timelines(ctx, 0)
	if err != nil {
		return err
	}

	identified := map[int64]store.Identified{}
	for _, one := range titles {
		identified[one.ID] = one
	}
	current := map[string]bool{}
	for _, one := range wanted {
		// A group of films alone is already in this order as a collection.
		members, shows := map[place]bool{}, 0
		for _, id := range one.items {
			title := identified[id]
			show := title.Kind == domain.KindShow
			members[place{show: show, provider: title.ProviderID}] = true
			if show {
				shows++
			}
		}
		if shows == 0 {
			continue
		}
		places := byRelease(moments, members)
		if len(places) < 2 {
			continue
		}
		source := releaseSource + one.source
		current[source] = true
		if _, err := r.DB.SaveTimeline(ctx, store.Timeline{
			Source: source, Title: one.title + " in release order",
		}, places); err != nil {
			return err
		}
	}

	for _, one := range had {
		if path, ok := strings.CutPrefix(one.Source, storySource); ok {
			// A list that cannot be read today is left as it was.
			if _, err := r.story(ctx, path, moments); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				r.logger().Warn("could not refresh a timeline", "timeline", one.Title, "error", err)
			}
		} else if !current[one.Source] {
			if err := r.DB.DeleteTimeline(ctx, one.ID); err != nil {
				return err
			}
		}
	}
	return r.DB.FollowTimelines(ctx)
}

// byRelease puts the films, and the episodes of the series, in the order they
// came out.
func byRelease(moments []store.Moment, members map[place]bool) [][]int64 {
	type dated struct {
		store.Moment
		when time.Time
	}
	var all []dated
	var last time.Time
	var series string
	for _, one := range moments {
		show := one.Kind == domain.KindEpisode
		if !members[place{show: show, provider: one.ProviderID}] {
			continue
		}
		when := one.Aired
		if show && series != one.ProviderID {
			series, last = one.ProviderID, time.Time{}
		}
		if when.IsZero() && show && one.Season > 0 {
			// Nobody has said, so with the episode before it.
			when = last
		}
		if when.IsZero() {
			when = time.Date(one.Year, time.December, 31, 0, 0, 0, 0, time.UTC)
		}
		if show && one.Season > 0 {
			last = when
		}
		all = append(all, dated{one, when})
	}
	slices.SortStableFunc(all, func(a, b dated) int {
		return cmp.Or(a.when.Compare(b.when), cmp.Compare(a.Title, b.Title), cmp.Compare(a.ProviderID, b.ProviderID),
			cmp.Compare(a.Season, b.Season), cmp.Compare(a.Episode, b.Episode), cmp.Compare(a.ID, b.ID))
	})

	var out [][]int64
	at := map[place]int{}
	for _, one := range all {
		key := placeOf(one.Moment)
		if i, ok := at[key]; ok {
			out[i] = append(out[i], one.ID)
			continue
		}
		at[key] = len(out)
		out = append(out, []int64{one.ID})
	}
	return out
}

// AddStory makes a timeline of a list somebody arranged, or refreshes the one
// already made of it.
func (r *Runner) AddStory(ctx context.Context, link string) (int64, error) {
	path, err := trakt.Path(link)
	if err != nil {
		return 0, err
	}
	moments, err := r.DB.Moments(ctx)
	if err != nil {
		return 0, err
	}
	id, err := r.story(ctx, path, moments)
	if err != nil {
		return 0, err
	}
	return id, r.DB.FollowTimelines(ctx)
}

func (r *Runner) story(ctx context.Context, path string, moments []store.Moment) (int64, error) {
	if r.Stories == nil {
		return 0, trakt.ErrNoKey
	}
	name, entries, err := r.Stories.List(ctx, path)
	if err != nil {
		return 0, err
	}
	if len(entries) == 0 {
		return 0, fmt.Errorf("there are no films or episodes on that list")
	}
	if name == "" {
		name = path[strings.LastIndexByte(path, '/')+1:]
	}
	places, missing := byStory(moments, entries)
	return r.DB.SaveTimeline(ctx, store.Timeline{
		Source: storySource + path, Title: name, Story: true, Missing: missing,
	}, places)
}

// byStory follows a list, and names what is on it and not in the library. A
// season or a series on the list stands for its episodes; specials only when
// the list asks for them.
func byStory(moments []store.Moment, entries []trakt.Entry) (places [][]int64, missing []string) {
	copies := map[place][]int64{}
	episodes := map[string][]place{}
	for _, one := range moments {
		key := placeOf(one)
		if key.show && copies[key] == nil {
			episodes[one.ProviderID] = append(episodes[one.ProviderID], key)
		}
		copies[key] = append(copies[key], one.ID)
	}
	for _, all := range episodes {
		slices.SortFunc(all, func(a, b place) int {
			return cmp.Or(cmp.Compare(a.season, b.season), cmp.Compare(a.episode, b.episode))
		})
	}

	for _, entry := range entries {
		var found [][]int64
		switch {
		case entry.ID == "":
		case !entry.Show:
			if ids := copies[place{provider: entry.ID}]; ids != nil {
				found = append(found, ids)
			}
		case entry.Season != nil && entry.Episode != nil:
			if ids := copies[place{true, entry.ID, *entry.Season, *entry.Episode}]; ids != nil {
				found = append(found, ids)
			}
		default:
			for _, key := range episodes[entry.ID] {
				if entry.Season == nil && key.season > 0 || entry.Season != nil && key.season == *entry.Season {
					found = append(found, copies[key])
				}
			}
		}
		if len(found) == 0 {
			missing = append(missing, entry.Name)
			continue
		}
		places = append(places, found...)
	}
	return places, missing
}
