package fromplex

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/inknironapps/bask-media-server/internal/artwork"
	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/store"
)

const (
	// detailBatch is how many things are asked about in one request.
	detailBatch = 50

	// pictureWorkers is how many pictures are asked for at once. Plex converts
	// each one, on a machine that may be playing something.
	pictureWorkers = 4

	// maxCast matches what is kept from any other provider.
	maxCast = 20
)

var errNoPicture = errors.New("Plex has no such picture")

// details brings over posters, summaries, ratings, genres and credits.
//
// Gaps are filled and nothing is replaced: what is here already came from a
// provider, a picture beside the file, or somebody's hand, and each of those
// is this library's own answer. That is also what lets a stopped run carry on.
func (in *importer) details(ctx context.Context, _ []directory) error {
	keys, items, err := in.toDescribe(ctx)
	if err != nil {
		return err
	}
	people, err := in.wantsPeople(ctx)
	if err != nil {
		return err
	}
	faces := map[string]string{}
	for start := 0; start < len(keys); start += detailBatch {
		in.report("copying posters and details", start, len(keys))
		batch := keys[start:min(start+detailBatch, len(keys))]
		got, err := in.plex.get(ctx, "/library/metadata/"+strings.Join(batch, ","), nil)
		if err != nil {
			return err
		}
		rows := slices.DeleteFunc(got.Metadata, func(r row) bool { return items[r.RatingKey].ID == 0 })
		if err := in.describe(ctx, rows, items, people, faces); err != nil {
			return err
		}
	}
	if err := in.DB.InheritArtwork(ctx); err != nil {
		return err
	}
	if err := in.DB.InheritRatings(ctx); err != nil {
		return err
	}
	return in.faces(ctx, faces)
}

// toDescribe is what to ask about, in Plex's keys, and the item each one is.
//
// Films and series are always asked about, because a cast may still be missing
// its photographs. The rest are many, so only the ones with a gap.
func (in *importer) toDescribe(ctx context.Context) ([]string, map[string]domain.Item, error) {
	ids := make([]int64, 0, len(in.items))
	for _, id := range in.items {
		ids = append(ids, id)
	}
	here, err := in.DB.ItemsByIDs(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	sections, err := in.DB.Sections(ctx)
	if err != nil {
		return nil, nil, err
	}
	leaveAlone := map[int64]bool{}
	for _, section := range sections {
		leaveAlone[section.ID] = !section.Settings.EnrichWanted()
	}

	var keys []string
	items := map[string]domain.Item{}
	for key, id := range in.items {
		item, found := here[id]
		if !found || item.Locked || leaveAlone[item.SectionID] {
			continue
		}
		switch item.Kind {
		case domain.KindMovie, domain.KindShow:
		case domain.KindSeason, domain.KindEpisode, domain.KindArtist, domain.KindAlbum:
			if item.PosterKey != "" && item.Summary != "" {
				continue
			}
		default:
			continue
		}
		keys = append(keys, key)
		items[key] = item
	}
	// Films and series first: they are what somebody looks at first.
	slices.SortFunc(keys, func(a, b string) int {
		if by := rank(items[a].Kind) - rank(items[b].Kind); by != 0 {
			return by
		}
		return int(items[a].ID - items[b].ID)
	})
	return keys, items, nil
}

func rank(kind domain.Kind) int {
	switch kind {
	case domain.KindMovie, domain.KindShow:
		return 0
	case domain.KindEpisode:
		return 2
	}
	return 1
}

func (in *importer) wantsPeople(ctx context.Context) (map[int64]bool, error) {
	sections, err := in.DB.Sections(ctx)
	if err != nil {
		return nil, err
	}
	out := map[int64]bool{}
	for _, section := range sections {
		out[section.ID] = section.Settings.PeopleWanted(section.Kind)
	}
	return out, nil
}

// describe fills in one batch.
func (in *importer) describe(ctx context.Context, rows []row, items map[string]domain.Item,
	people map[int64]bool, faces map[string]string) error {
	if err := in.unbadge(ctx, rows, items); err != nil {
		return err
	}
	posters, backdrops := make([]string, len(rows)), make([]string, len(rows))
	for i, r := range rows {
		item := items[r.RatingKey]
		if item.PosterKey == "" && r.Thumb != "" {
			width, height := 1000, 1500
			switch item.Kind {
			case domain.KindEpisode:
				width, height = 800, 450
			case domain.KindArtist, domain.KindAlbum:
				width, height = 1000, 1000
			}
			posters[i] = in.plex.picture(r.Thumb, width, height)
		}
		// A season and an episode answer with the backdrop of their series.
		if item.ArtKey == "" && r.Art != "" && rank(item.Kind) == 0 {
			backdrops[i] = in.plex.picture(r.Art, 1920, 1080)
		}
	}
	kept, err := in.pictures(ctx, append(slices.Clone(posters), backdrops...))
	if err != nil {
		return err
	}
	for i, r := range rows {
		item := items[r.RatingKey]
		if err := in.fill(ctx, item, r, kept[posters[i]], kept[backdrops[i]]); err != nil {
			return err
		}
		if rank(item.Kind) == 0 && people[item.SectionID] {
			if err := in.credits(ctx, item, r, faces); err != nil {
				return err
			}
		}
	}
	return nil
}

// badgeLabel is what Kometa puts on a thing whose poster it has drawn on.
const badgeLabel = "Overlay"

// unbadge finds the poster underneath the one Kometa drew resolutions and
// scores onto. Those describe the file as it was that day, and would be part
// of the picture here for good.
//
// Kometa's own is always an upload, so the first that is not one is Plex's
// first choice of the real ones. Where there is none, the badged one stays: it
// is still a poster.
func (in *importer) unbadge(ctx context.Context, rows []row, items map[string]domain.Item) error {
	if in.Artwork == nil {
		return nil
	}
	var badged []*row
	for i := range rows {
		if items[rows[i].RatingKey].PosterKey == "" &&
			slices.ContainsFunc(rows[i].Label, func(t tag) bool { return strings.EqualFold(t.Tag, badgeLabel) }) {
			badged = append(badged, &rows[i])
		}
	}
	return each(ctx, badged, func(r *row) {
		offered, err := in.plex.get(ctx, "/library/metadata/"+url.PathEscape(r.RatingKey)+"/posters", nil)
		if err != nil {
			return
		}
		for _, poster := range offered.Metadata {
			if poster.Key != "" && !strings.HasPrefix(poster.RatingKey, "upload:") {
				r.Thumb = poster.Key
				return
			}
		}
	})
}

// each does something to every one of a list, a few at a time.
func each[T any](ctx context.Context, list []T, do func(T)) error {
	var (
		group sync.WaitGroup
		queue = make(chan T)
	)
	for range pictureWorkers {
		group.Go(func() {
			for one := range queue {
				do(one)
			}
		})
	}
	for _, one := range list {
		if ctx.Err() != nil {
			break
		}
		queue <- one
	}
	close(queue)
	group.Wait()
	return ctx.Err()
}

func (in *importer) fill(ctx context.Context, item domain.Item, r row, poster, backdrop string) error {
	summary, provider := "", ""
	if item.Summary == "" {
		summary = strings.TrimSpace(r.Summary)
	}
	if item.ProviderID == "" && rank(item.Kind) == 0 {
		provider = r.tmdb()
	}
	if summary != "" || poster != "" || backdrop != "" {
		// Only with something to say. An item Plex never matched stays one
		// that a metadata provider has not been asked about.
		if err := in.DB.SaveMetadata(ctx, item.ID, provider, summary, poster, backdrop); err != nil {
			return err
		}
		in.result.Described++
	}
	// Some tools write a score or a source into this field to draw it on a
	// poster. Only something that is a rating is taken for one.
	if item.Rating == "" && domain.AgeOfRating(r.ContentRating) != domain.UnknownAge {
		if err := in.DB.SetRating(ctx, item.ID, r.ContentRating); err != nil {
			return err
		}
	}
	if genres := names(r.Genre); len(item.Genres) == 0 && len(genres) > 0 {
		if err := in.DB.SetGenres(ctx, item.ID, genres); err != nil {
			return err
		}
	}
	if item.Aired.IsZero() {
		if aired, err := time.Parse(time.DateOnly, r.Aired); err == nil {
			return in.DB.SetAired(ctx, item.ID, aired)
		}
	}
	return nil
}

// credits writes who made a thing, and notes whose photograph is wanted.
func (in *importer) credits(ctx context.Context, item domain.Item, r row, faces map[string]string) error {
	if item.Studio == "" {
		if err := in.DB.SetStudio(ctx, item.ID, r.Studio); err != nil {
			return err
		}
	}
	var credits []store.Credit
	add := func(role domain.CreditRole, people []tag) {
		for i, person := range people {
			name := strings.Join(strings.Fields(person.Tag), " ")
			if name == "" {
				continue
			}
			credits = append(credits, store.Credit{
				Credit: domain.Credit{Name: name, Role: role, Part: person.Role}, Position: i,
			})
			if person.Thumb != "" && faces[name] == "" {
				faces[name] = person.Thumb
			}
		}
	}
	add(domain.CreditDirector, r.Director)
	add(domain.CreditWriter, r.Writer)
	// The cast before the producers, who are many and would push it off the
	// end of what is kept.
	add(domain.CreditActor, r.Role[:min(len(r.Role), maxCast)])
	add(domain.CreditProducer, r.Producer)
	if len(credits) == 0 {
		return nil
	}
	existing, err := in.DB.Credits(ctx, item.ID)
	if err != nil || len(existing) > 0 {
		return err
	}
	return in.DB.SetCredits(ctx, item.ID, credits)
}

// faces brings over photographs of the people credited, which are the most
// numerous pictures and the least missed, so they come after everything else.
func (in *importer) faces(ctx context.Context, faces map[string]string) error {
	if in.Artwork == nil {
		return nil
	}
	without, err := in.DB.WithoutPictures(ctx)
	if err != nil {
		return err
	}
	var who []string
	for name := range faces {
		if without[name] {
			who = append(who, name)
		}
	}
	slices.Sort(who)
	for start := 0; start < len(who); start += detailBatch {
		in.report("copying photographs of the cast", start, len(who))
		batch := who[start:min(start+detailBatch, len(who))]
		wanted := make([]string, len(batch))
		for i, name := range batch {
			wanted[i] = in.plex.picture(faces[name], 300, 450)
		}
		kept, err := in.pictures(ctx, wanted)
		if err != nil {
			return err
		}
		for i, name := range batch {
			if key := kept[wanted[i]]; key != "" {
				if err := in.DB.SetPicture(ctx, name, key); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// pictures fetches a batch and returns the key each address is kept under.
// One that could not be had is counted and left out: a missing poster is not
// worth losing the rest over, and the next run asks again.
func (in *importer) pictures(ctx context.Context, wanted []string) (map[string]string, error) {
	kept := map[string]string{}
	if in.Artwork == nil {
		return kept, nil
	}
	seen := map[string]bool{"": true}
	wanted = slices.DeleteFunc(slices.Clone(wanted), func(from string) bool {
		again := seen[from]
		seen[from] = true
		return again
	})
	var mu sync.Mutex
	err := each(ctx, wanted, func(from string) {
		key, err := in.picture(ctx, from)
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			in.result.Lost++
			return
		}
		kept[from] = key
		in.result.Pictures++
	})
	return kept, err
}

func (in *importer) picture(ctx context.Context, from string) (string, error) {
	key := artwork.Key(from)
	if in.Artwork.Has(key) {
		return key, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := in.plex.do(ctx, from, "image/jpeg")
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", errNoPicture
	}
	return key, in.Artwork.Keep(key, res.Body)
}

// tmdb is the film or series in the namespace this server's own provider
// uses, so correcting a match or a later pass starts from the right one.
func (r row) tmdb() string {
	for _, guid := range r.Guid {
		if parsed, err := url.Parse(guid.ID); err == nil && parsed.Scheme == "tmdb" {
			return parsed.Host
		}
	}
	return ""
}

func names(tags []tag) []string {
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		out = append(out, t.Tag)
	}
	return out
}
