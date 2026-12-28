package plexapi

import (
	"context"
	"encoding/xml"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/store"
)

// The rows of a home screen, and search. Plex calls a row a hub: a title, a
// few things to look at, and the address of the rest.

// hub is one row.
type hub struct {
	Key        string  `xml:"key,attr,omitempty" json:"key,omitempty"`
	Title      string  `xml:"title,attr" json:"title"`
	Type       string  `xml:"type,attr" json:"type"`
	Identifier string  `xml:"hubIdentifier,attr" json:"hubIdentifier"`
	Context    string  `xml:"context,attr,omitempty" json:"context,omitempty"`
	Size       int     `xml:"size,attr" json:"size"`
	More       bool    `xml:"more,attr" json:"more"`
	Style      string  `xml:"style,attr" json:"style"`
	Promoted   bool    `xml:"promoted,attr,omitempty" json:"promoted,omitempty"`
	Metadata   entries `json:"Metadata,omitempty"`
}

// entries writes each row under its own element name in XML.
type entries []entry

func (list entries) MarshalXML(enc *xml.Encoder, _ xml.StartElement) error {
	for _, e := range list {
		if err := enc.EncodeElement(e, xml.StartElement{Name: xml.Name{Local: elementName(e)}}); err != nil {
			return err
		}
	}
	return nil
}

func elementName(e entry) string {
	if e.Elem == "" {
		return "Directory"
	}
	return e.Elem
}

// found is one search result in the newer of Plex's two shapes.
type found struct {
	Score    float64 `xml:"score,attr" json:"score"`
	Metadata entry   `xml:"-" json:"Metadata"`
}

const (
	hubSize    = 12
	hubSizeMax = 50
)

func hubCount(r *http.Request) int {
	n := intFrom(r, "count")
	if n <= 0 {
		n = intFrom(r, "limit")
	}
	if n <= 0 {
		return hubSize
	}
	return min(n, hubSizeMax)
}

// row fills a hub from items, keeping one more than it shows to know whether
// there is more.
func (s *Server) row(ctx context.Context, h hub, items []domain.Item, count int) hub {
	if len(items) > count {
		items, h.More = items[:count], true
	}
	var out container
	s.appendItems(ctx, &out, nil, items, extras{})
	h.Metadata, h.Size, h.Style = out.Metadata, len(out.Metadata), "shelf"
	if h.Context == "" {
		h.Context = "hub." + h.Identifier
	}
	return h
}

func within(items []domain.Item, section int64) []domain.Item {
	if section == 0 {
		return items
	}
	return slices.DeleteFunc(slices.Clone(items), func(it domain.Item) bool { return it.SectionID != section })
}

func (s *Server) continuing(ctx context.Context, section int64) ([]domain.Item, error) {
	items, err := s.db(ctx).ContinueWatching(ctx, userFrom(ctx).ID, hubSizeMax)
	return within(items, section), err
}

// onDeck is the next episode of whatever somebody is part way through.
func (s *Server) onDeck(ctx context.Context, section int64) ([]domain.Item, error) {
	items, err := s.db(ctx).NextUp(ctx, userFrom(ctx).ID, 100)
	return within(items, section), err
}

// recent is what arrived last in one library.
func (s *Server) recent(ctx context.Context, section domain.Section, page store.Page) ([]domain.Item, int, error) {
	page.Sort, page.Desc = store.SortAdded, true
	switch section.Kind {
	case domain.SectionShows:
		return s.db(ctx).LatestShows(ctx, section.ID, page)
	case domain.SectionMusic, domain.SectionAudiobooks:
		return s.db(ctx).Inside(ctx, store.Nested{Section: section.ID, Kind: domain.KindAlbum, Page: page})
	default:
		return s.db(ctx).SectionItems(ctx, section.ID, section.Kind.TopKind(), page)
	}
}

// recentHub names a library's newest row the way Plex does, which is what
// clients recognise it by.
func recentHub(section domain.Section) hub {
	number, identifier := 1, "movie"
	switch section.Kind {
	case domain.SectionShows:
		number, identifier = 2, "tv"
	case domain.SectionMusic, domain.SectionAudiobooks:
		number, identifier = 9, "music"
	case domain.SectionPhotos:
		number, identifier = 14, "photo"
	}
	id := strconv.FormatInt(section.ID, 10)
	kind := map[int]string{1: "movie", 2: "show", 9: "album", 14: "photo"}[number]
	return hub{
		Key:   "/hubs/home/recentlyAdded?type=" + strconv.Itoa(number) + "&sectionID=" + id,
		Title: "Recently Added in " + section.Title, Type: kind, Promoted: true,
		Identifier: identifier + ".recentlyadded." + id, Context: "hub." + identifier + ".recentlyadded",
	}
}

// hubs is the home screen: where somebody was, what comes next, and what is
// new in each library they can see.
func (s *Server) hubs(w http.ResponseWriter, r *http.Request) {
	ctx, count := r.Context(), hubCount(r)
	var only []string
	if asked := r.URL.Query().Get("identifier"); asked != "" {
		only = strings.Split(asked, ",")
	}
	wanted := func(identifier string) bool { return only == nil || slices.Contains(only, identifier) }

	var rows []hub
	if wanted("home.continue") {
		items, err := s.continuing(ctx, 0)
		if err != nil {
			s.fail(w, "continue watching", err)
			return
		}
		rows = append(rows, s.row(ctx, hub{
			Key: "/hubs/home/continueWatching", Title: "Continue Watching", Type: "mixed", Identifier: "home.continue", Promoted: true,
		}, items, count))
	}
	if wanted("home.ondeck") {
		items, err := s.onDeck(ctx, 0)
		if err != nil {
			s.fail(w, "on deck", err)
			return
		}
		rows = append(rows, s.row(ctx, hub{
			Key: "/hubs/home/onDeck", Title: "On Deck", Type: "episode", Identifier: "home.ondeck", Promoted: true,
		}, items, count))
	}
	if only == nil || slices.ContainsFunc(only, func(one string) bool { return strings.Contains(one, "recent") }) {
		sections, err := s.db(ctx).Sections(ctx)
		if err != nil {
			s.fail(w, "list sections", err)
			return
		}
		for _, section := range sections {
			items, _, err := s.recent(ctx, section, store.Page{Size: count + 1})
			if err != nil {
				s.fail(w, "recently added", err)
				return
			}
			rows = append(rows, s.row(ctx, recentHub(section), items, count))
		}
	}
	writeHubs(w, r, rows)
}

// writeHubs leaves out the rows with nothing in them.
func writeHubs(w http.ResponseWriter, r *http.Request, rows []hub) {
	rows = slices.DeleteFunc(rows, func(h hub) bool { return h.Size == 0 })
	write(w, r, container{Identifier: "com.plexapp.plugins.library", Size: len(rows), Hub: rows})
}

// sectionHubs is a library's own front page.
func (s *Server) sectionHubs(w http.ResponseWriter, r *http.Request) {
	section, ok := s.sectionNamed(w, r)
	if !ok {
		return
	}
	ctx, count := r.Context(), hubCount(r)
	id := strconv.FormatInt(section.ID, 10)
	kind := map[domain.SectionKind]string{domain.SectionMovies: "movie", domain.SectionShows: "tv"}[section.Kind]
	var rows []hub

	if kind != "" {
		items, err := s.continuing(ctx, section.ID)
		if err != nil {
			s.fail(w, "continue watching", err)
			return
		}
		rows = append(rows, s.row(ctx, hub{
			Key: "/hubs/sections/" + id + "/continueWatching/items", Title: "Continue Watching",
			Type: map[string]string{"movie": "movie", "tv": "episode"}[kind], Identifier: kind + ".inprogress." + id, Context: "hub." + kind + ".inprogress",
		}, items, count))
	}
	if kind == "tv" {
		items, err := s.onDeck(ctx, section.ID)
		if err != nil {
			s.fail(w, "on deck", err)
			return
		}
		rows = append(rows, s.row(ctx, hub{
			Key: "/library/onDeck?sectionID=" + id, Title: "On Deck", Type: "episode", Identifier: "tv.ondeck." + id, Context: "hub.tv.ondeck",
		}, items, count))
	}
	items, _, err := s.recent(ctx, *section, store.Page{Size: count + 1})
	if err != nil {
		s.fail(w, "recently added", err)
		return
	}
	rows = append(rows, s.row(ctx, recentHub(*section), items, count))

	if kind != "" {
		top := section.Kind.TopKind()
		page := store.Page{Size: count + 1, Sort: store.SortYear, Desc: true}
		if items, _, err = s.db(ctx).SectionItems(ctx, section.ID, top, page); err != nil {
			s.fail(w, "newest", err)
			return
		}
		rows = append(rows, s.row(ctx, hub{
			Key: "/library/sections/" + id + "/all?sort=year:desc", Title: "Newest " + section.Title, Type: plexType(top),
			Identifier: kind + ".recentlyreleased." + id, Context: "hub." + kind + ".recentlyreleased",
		}, items, count))
	}
	writeHubs(w, r, rows)
}

// sectionNamed is the library in the address, or an answer saying why not.
func (s *Server) sectionNamed(w http.ResponseWriter, r *http.Request) (*domain.Section, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad section", http.StatusBadRequest)
		return nil, false
	}
	section, err := s.db(r.Context()).Section(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "no such section", http.StatusNotFound)
		return nil, false
	}
	if err != nil {
		s.fail(w, "read section", err)
		return nil, false
	}
	return section, true
}

// list answers with items as they are, for the address behind a row.
func (s *Server) list(w http.ResponseWriter, r *http.Request, title string, items []domain.Item, total int) {
	out := container{
		Identifier: "com.plexapp.plugins.library", MediaTagPrefix: "/system/bundle/media/flags/", AllowSync: true,
		Title1: title, TotalSize: total, Offset: pageFrom(r).Start,
	}
	s.appendItems(r.Context(), &out, nil, items, extrasFrom(r))
	write(w, r, out)
}

func (s *Server) continueItems(w http.ResponseWriter, r *http.Request) {
	section, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	items, err := s.continuing(r.Context(), section)
	if err != nil {
		s.fail(w, "continue watching", err)
		return
	}
	s.listWindow(w, r, "Continue Watching", items)
}

func (s *Server) onDeckItems(w http.ResponseWriter, r *http.Request) {
	items, err := s.onDeck(r.Context(), int64(intFrom(r, "sectionID")))
	if err != nil {
		s.fail(w, "on deck", err)
		return
	}
	s.listWindow(w, r, "On Deck", items)
}

// listWindow is for the rows that are read whole and are never long.
func (s *Server) listWindow(w http.ResponseWriter, r *http.Request, title string, items []domain.Item) {
	start, size := pageFrom(r).Window(len(items) + 1)
	total := len(items)
	items = items[min(start, total):min(start+size, total)]
	s.list(w, r, title, items, total)
}

func (s *Server) recentItems(w http.ResponseWriter, r *http.Request) {
	ctx, page := r.Context(), pageFrom(r)
	if id := int64(intFrom(r, "sectionID")); id != 0 {
		section, err := s.db(ctx).Section(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "no such section", http.StatusNotFound)
			return
		}
		if err != nil {
			s.fail(w, "read section", err)
			return
		}
		items, total, err := s.recent(ctx, *section, page)
		if err != nil {
			s.fail(w, "recently added", err)
			return
		}
		s.list(w, r, "Recently Added", items, total)
		return
	}
	items, err := s.db(ctx).RecentlyAdded(ctx, 200)
	if err != nil {
		s.fail(w, "recently added", err)
		return
	}
	s.listWindow(w, r, "Recently Added", items)
}

// relatedHubs is what is worth a look after this: the collections it is in,
// and the rest of what its director and its lead made.
func (s *Server) relatedHubs(w http.ResponseWriter, r *http.Request) {
	ctx, count := r.Context(), hubCount(r)
	id, err := ratingKeyOf(r.PathValue("key"))
	if err != nil {
		http.Error(w, "bad key", http.StatusBadRequest)
		return
	}
	item, err := s.db(ctx).Item(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "no such item", http.StatusNotFound)
		return
	}
	if err != nil {
		s.fail(w, "read item", err)
		return
	}
	var rows []hub
	in, err := s.db(ctx).CollectionsOf(ctx, []int64{id})
	if err != nil {
		s.fail(w, "read collections", err)
		return
	}
	for _, c := range in[id] {
		items, _, err := s.db(ctx).CollectionItems(ctx, c.ID, store.Page{Size: count + 2})
		if err != nil {
			s.fail(w, "read collection", err)
			return
		}
		key := strconv.FormatInt(c.ID, 10)
		rows = append(rows, s.row(ctx, hub{
			Key: "/library/collections/" + key + "/children", Title: c.Title, Type: plexType(item.Kind),
			Identifier: "collection.related." + key, Context: "hub.collection.related",
		}, without(items, id), count))
	}

	if item.ParentID == nil {
		seen := map[string]bool{}
		for _, role := range []domain.CreditRole{domain.CreditDirector, domain.CreditActor} {
			at := slices.IndexFunc(item.People, func(c domain.Credit) bool { return c.Role == role && !seen[c.Name] })
			if at < 0 {
				continue
			}
			name := item.People[at].Name
			seen[name] = true
			items, _, err := s.db(ctx).SectionItems(ctx, item.SectionID, item.Kind, store.Page{
				Size: count + 2, Sort: store.SortYear, Desc: true,
				People: []store.CreditFilter{{Roles: []domain.CreditRole{role}, Names: []string{name}}},
			})
			if err != nil {
				s.fail(w, "read what else they made", err)
				return
			}
			title := "More with " + name
			if role == domain.CreditDirector {
				title = "More by " + name
			}
			rows = append(rows, s.row(ctx, hub{
				Key:   "/library/sections/" + strconv.FormatInt(item.SectionID, 10) + "/all?" + string(role) + "=" + url.QueryEscape(name),
				Title: title, Type: plexType(item.Kind), Identifier: "more." + string(role), Context: "hub.more",
			}, without(items, id), count))
		}
	}
	writeHubs(w, r, rows)
}

func without(items []domain.Item, id int64) []domain.Item {
	return slices.DeleteFunc(items, func(it domain.Item) bool { return it.ID == id })
}

// searchHubs is search with a row for each sort of thing.
func (s *Server) searchHubs(w http.ResponseWriter, r *http.Request) {
	items, ok := s.searched(w, r)
	if !ok {
		return
	}
	titles := []struct {
		kind  domain.Kind
		title string
	}{
		{domain.KindMovie, "Movies"},
		{domain.KindShow, "Shows"},
		{domain.KindEpisode, "Episodes"},
		{domain.KindArtist, "Artists"},
		{domain.KindAlbum, "Albums"},
		{domain.KindTrack, "Tracks"},
		{domain.KindPhotoAlbum, "Photo Albums"},
	}
	count := hubCount(r)
	var rows []hub
	for _, one := range titles {
		of := slices.DeleteFunc(slices.Clone(items), func(it domain.Item) bool { return it.Kind != one.kind })
		kind := plexType(one.kind)
		rows = append(rows, s.row(r.Context(), hub{Title: one.title, Type: kind, Identifier: kind}, of, count))
	}
	writeHubs(w, r, rows)
}

// searchResults is the same answer in one list, which is what Plex's newer
// search route gives.
func (s *Server) searchResults(w http.ResponseWriter, r *http.Request) {
	items, ok := s.searched(w, r)
	if !ok {
		return
	}
	if limit := intFrom(r, "limit"); limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	var out container
	s.appendItems(r.Context(), &out, nil, items, extrasFrom(r))
	results := make([]found, 0, len(out.Metadata))
	for i, e := range out.Metadata {
		results = append(results, found{Score: 1 - float64(i)/float64(len(out.Metadata)+1), Metadata: e})
	}
	write(w, r, container{Identifier: "com.plexapp.plugins.library", Size: len(results), SearchResult: results})
}

// searched runs the search and keeps the sorts of thing that were asked for.
func (s *Server) searched(w http.ResponseWriter, r *http.Request) ([]domain.Item, bool) {
	query := strings.TrimSpace(r.URL.Query().Get("query"))
	if query == "" {
		return nil, true
	}
	items, _, err := s.db(r.Context()).Search(r.Context(), query, store.Page{})
	if err != nil {
		s.fail(w, "search", err)
		return nil, false
	}
	asked := r.URL.Query().Get("searchTypes")
	if asked == "" {
		return items, true
	}
	kinds := map[domain.Kind]bool{}
	for _, one := range strings.Split(asked, ",") {
		switch strings.TrimSpace(one) {
		case "movies":
			kinds[domain.KindMovie] = true
		case "tv":
			kinds[domain.KindShow], kinds[domain.KindEpisode] = true, true
		case "music":
			kinds[domain.KindArtist], kinds[domain.KindAlbum], kinds[domain.KindTrack] = true, true, true
		case "photos":
			kinds[domain.KindPhotoAlbum], kinds[domain.KindPhoto] = true, true
		}
	}
	return slices.DeleteFunc(items, func(it domain.Item) bool { return !kinds[it.Kind] }), true
}

// kindNumbered is Plex's number for a sort of thing.
func kindNumbered(n int) domain.Kind {
	return map[int]domain.Kind{
		1: domain.KindMovie, 2: domain.KindShow, 3: domain.KindSeason, 4: domain.KindEpisode,
		8: domain.KindArtist, 9: domain.KindAlbum, 10: domain.KindTrack, 13: domain.KindPhoto, 14: domain.KindPhotoAlbum,
	}[n]
}

// nestedWanted reads a listing of what is below the top of a library, and is
// false for an ordinary one.
func nestedWanted(r *http.Request, top domain.Kind) (store.Nested, bool) {
	kind := kindNumbered(intFrom(r, "type"))
	switch kind {
	case domain.KindSeason, domain.KindEpisode, domain.KindAlbum, domain.KindTrack, domain.KindPhoto:
	default:
		return store.Nested{}, false
	}
	if kind == top {
		return store.Nested{}, false
	}
	want := store.Nested{Kind: kind, Page: pageFrom(r)}
	want.Sort, want.Desc = store.ParseSort(r.URL.Query().Get("sort"))
	for _, name := range []string{"show.id", "artist.id", "season.id", "album.id"} {
		for _, one := range strings.Split(r.URL.Query().Get(name), ",") {
			if id, err := strconv.ParseInt(one, 10, 64); err == nil {
				want.Above = append(want.Above, id)
			}
		}
	}
	if n, err := strconv.Atoi(r.URL.Query().Get("season.index")); err == nil {
		want.Season = &n
	}
	return want, true
}

// everything is the listing across all libraries, which clients use to look
// something up rather than to browse.
func (s *Server) everything(w http.ResponseWriter, r *http.Request) {
	if want, nested := nestedWanted(r, ""); nested {
		items, total, err := s.db(r.Context()).Inside(r.Context(), want)
		if err != nil {
			s.fail(w, "list items", err)
			return
		}
		s.list(w, r, "", items, total)
		return
	}
	var ids []string
	for _, guid := range strings.Split(r.URL.Query().Get("guid"), ",") {
		if id, ours := strings.CutPrefix(strings.TrimSpace(guid), "tmdb://"); ours && id != "" {
			ids = append(ids, id)
		}
	}
	kind := kindNumbered(intFrom(r, "type"))
	items, err := s.db(r.Context()).ByProvider(r.Context(), kind, ids)
	if err != nil {
		s.fail(w, "look up", err)
		return
	}
	s.list(w, r, "", items, len(items))
}

// grandchildren is what there is to play under a show, a season, an artist
// or an album, a page at a time.
func (s *Server) grandchildren(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("key"), 10, 64)
	if err != nil {
		http.Error(w, "bad key", http.StatusBadRequest)
		return
	}
	item, err := s.db(r.Context()).Item(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "no such item", http.StatusNotFound)
		return
	}
	if err != nil {
		s.fail(w, "read item", err)
		return
	}
	kind := domain.KindEpisode
	if item.Kind == domain.KindArtist || item.Kind == domain.KindAlbum {
		kind = domain.KindTrack
	}
	items, total, err := s.db(r.Context()).Inside(r.Context(), store.Nested{Kind: kind, Above: []int64{id}, Page: pageFrom(r)})
	if err != nil {
		s.fail(w, "list what is inside", err)
		return
	}
	s.list(w, r, item.Title, items, total)
}

// nextOf is the episode to go on with in one series: the next one for
// somebody who has started it, and the first for somebody who has not.
func (s *Server) nextOf(ctx context.Context, show int64) *entry {
	next, err := s.db(ctx).NextIn(ctx, userFrom(ctx).ID, show)
	if err != nil {
		s.logger().Warn("could not work out the next episode", "item", show, "error", err)
	}
	if next == nil {
		return nil
	}
	var out container
	s.appendItems(ctx, &out, nil, []domain.Item{*next}, extras{})
	return &out.Metadata[0]
}
