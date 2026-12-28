package importing_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inknironapps/bask-media-server/internal/artwork"
	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/importing"
	"github.com/inknironapps/bask-media-server/internal/scan"
	"github.com/inknironapps/bask-media-server/internal/store"
)

type house struct {
	db    *store.DB
	user  domain.User
	films map[string]int64
	show  int64
	ep    int64
	opts  importing.Options

	// noPictures is a Plex that answers everything but those.
	noPictures bool
}

// described is what this Plex says about each thing when asked by key.
var described = map[string]string{
	"1": `{"ratingKey":"1","type":"movie","summary":"Twelve ships.","contentRating":"PG-13","studio":"Paramount",
		"originallyAvailableAt":"2016-11-11","thumb":"/library/metadata/1/thumb/5","art":"/library/metadata/1/art/5",
		"guid":"plex://movie/5d77","Guid":[{"id":"imdb://tt2543164"},{"id":"tmdb://329865"}],"Genre":[{"tag":"Drama"}],
		"Director":[{"tag":"Denis Villeneuve"}],
		"Role":[{"tag":"Amy Adams","role":"Louise Banks","thumb":"https://metadata.example/amy.jpg"},{"tag":"Jeremy Renner","role":"Ian"}]}`,
	"2":  `{"ratingKey":"2","type":"movie","summary":"Potatoes.","contentRating":"tmdb"}`,
	"10": `{"ratingKey":"10","type":"show","summary":"Dinosaurs.","contentRating":"TV-PG","Label":[{"tag":"Overlay"}],"thumb":"/library/metadata/10/thumb/5"}`,
	"11": `{"ratingKey":"11","type":"season"}`,
	"12": `{"ratingKey":"12","type":"episode","summary":"They crash.","thumb":"/library/metadata/12/thumb/5","art":"/library/metadata/10/art/5"}`,
}

// newHouse is a scanned library here, and a Plex server holding the same files
// under paths written the way Windows and a different hand would.
func newHouse(t *testing.T) *house {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	arrival := filepath.Join(root, "Movies", "Arrival (2016)", "Arrival (2016).mkv")
	martian := filepath.Join(root, "Movies", "The Martian (2015)", "The Martian (2015).mkv")
	part := filepath.Join(root, "TV", "Dinotopia (2002)", "Season 01", "S01E01 - Part 1.mkv")
	for _, path := range []string{arrival, martian, part} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	db, err := store.Open(ctx, filepath.Join(root, "bms.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for title, kind := range map[string]domain.SectionKind{"Movies": domain.SectionMovies, "TV": domain.SectionShows} {
		section, err := db.CreateSection(ctx, title, kind, []string{filepath.Join(root, title)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := (&scan.Scanner{DB: db, Workers: 1}).Section(ctx, *section); err != nil {
			t.Fatal(err)
		}
	}
	user, err := db.CreateUser(ctx, "owner", true)
	if err != nil {
		t.Fatal(err)
	}
	paths, err := db.ItemsByPath(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h := &house{db: db, user: *user, films: map[string]int64{
		"arrival": paths[store.PathKey(arrival)], "martian": paths[store.PathKey(martian)],
	}, ep: paths[store.PathKey(part)]}
	episode, err := db.Item(ctx, h.ep)
	if err != nil {
		t.Fatal(err)
	}
	season, err := db.Item(ctx, *episode.ParentID)
	if err != nil {
		t.Fatal(err)
	}
	h.show = *season.ParentID

	file := func(path string) string {
		return fmt.Sprintf(`"Media":[{"Part":[{"file":%q}]}]`, strings.ToUpper(strings.ReplaceAll(path, "/", `\`)))
	}
	answers := map[string]string{
		"/library/sections": `"Directory":[{"key":"8","type":"movie","title":"Movies"},{"key":"9","type":"show","title":"TV"},{"key":"3","type":"photo","title":"Photos"}]`,
		"/library/sections/8/all": `"totalSize":3,"Metadata":[
			{"ratingKey":"1","guid":"plex://movie/5d77","type":"movie","viewCount":2,"lastViewedAt":1700000000,"duration":6000000,"userRating":10,` + file(arrival) + `},
			{"ratingKey":"2","type":"movie","viewCount":1,"viewOffset":600000,"lastViewedAt":1700000500,"duration":8000000,` + file(martian) + `},
			{"ratingKey":"3","type":"movie","viewCount":1,"lastViewedAt":1700000000,"Media":[{"Part":[{"file":"P:\\gone.mkv"}]}]}]`,
		"/library/sections/9/all": `"Metadata":[{"ratingKey":"12","parentRatingKey":"11","grandparentRatingKey":"10","type":"episode",` + file(part) + `}]`,
		"/status/sessions/history/all": `"Metadata":[
			{"type":"movie","title":"Long Gone","viewedAt":1500000000,"accountID":1},
			{"ratingKey":"12","type":"episode","title":"Part 1","grandparentTitle":"Dinotopia","parentIndex":1,"index":1,"viewedAt":1600000000,"accountID":1},
			{"ratingKey":"1","type":"movie","title":"Arrival","viewedAt":1650000000,"accountID":7}]`,
		"/playlists": `"Metadata":[
			{"ratingKey":"50","title":"Order","smart":false},
			{"ratingKey":"51","title":"Unwatched","smart":true}]`,
		"/playlists/50/items":              `"Metadata":[{"ratingKey":"12"},{"ratingKey":"3"},{"ratingKey":"1"},{"ratingKey":"12"}]`,
		"/library/sections/8/collections":  `"Metadata":[{"ratingKey":"60","title":"Best"},{"ratingKey":"61","title":"New","smart":"1"}]`,
		"/library/sections/9/collections":  `"Metadata":[{"ratingKey":"62","title":"Best"}]`,
		"/library/collections/60/children": `"Metadata":[{"ratingKey":"2"}]`,
		"/library/collections/62/children": `"Metadata":[{"ratingKey":"10","type":"show"}]`,
	}
	plex := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("%s %s: an import must not change anything", r.Method, r.URL.Path)
		}
		if r.URL.Query().Has("X-Plex-Token") {
			t.Error("the token was put in the address")
		}
		if r.Header.Get("X-Plex-Token") != "secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/photo/:/transcode" {
			if h.noPictures {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte("\xff\xd8\xff" + r.URL.Query().Get("url")))
			return
		}
		if r.URL.Path == "/library/metadata/10/posters" {
			_, _ = w.Write([]byte(`{"MediaContainer":{"Metadata":[
				{"ratingKey":"upload://posters/1","key":"/library/metadata/10/file?url=badged","selected":true},
				{"ratingKey":"https://images.example/clean.jpg","key":"https://images.example/clean.jpg"},
				{"ratingKey":"https://images.example/other.jpg","key":"https://images.example/other.jpg"}]}}`))
			return
		}
		if keys, found := strings.CutPrefix(r.URL.Path, "/library/metadata/"); found {
			var rows []string
			for _, key := range strings.Split(keys, ",") {
				rows = append(rows, described[key])
			}
			fmt.Fprintf(w, `{"MediaContainer":{"Metadata":[%s]}}`, strings.Join(rows, ","))
			return
		}
		body, found := answers[r.URL.Path]
		if !found {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprintf(w, `{"MediaContainer":{%s}}`, body)
	}))
	t.Cleanup(plex.Close)
	h.opts = importing.Options{DB: db, Address: plex.URL + "/", Token: "secret", User: *user, Household: true}
	return h
}

func (h *house) run(t *testing.T) importing.Result {
	t.Helper()
	result, err := importing.Run(context.Background(), h.opts, func(string, int, int) {})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestEverythingComesOver(t *testing.T) {
	h := newHouse(t)
	ctx := context.Background()
	got := h.run(t)
	want := importing.Result{
		Matched: 3, Missing: 1, Progress: 2, Plays: 2, OtherPlays: 1, Favourites: 1,
		Playlists: 1, Collections: 1, Smart: 2, Dropped: 1,
	}
	if got != want {
		t.Errorf("result\n got %+v\nwant %+v", got, want)
	}

	progress, err := h.db.Progress(ctx, h.user.ID, []int64{h.films["arrival"], h.films["martian"], h.ep})
	if err != nil {
		t.Fatal(err)
	}
	if p := progress[h.films["arrival"]]; !p.Watched || p.ViewCount != 2 || p.UpdatedAt.Unix() != 1700000000 {
		t.Errorf("a film seen twice came over as %+v", p)
	}
	if p := progress[h.films["martian"]]; p.Watched || p.Offset != 10*time.Minute {
		t.Errorf("a film being watched again came over as %+v", p)
	}
	if _, found := progress[h.ep]; found {
		t.Error("an episode nobody watched has progress")
	}
	if resume, err := h.db.ContinueWatching(ctx, h.user.ID, 10); err != nil || len(resume) != 1 || resume[0].ID != h.films["martian"] {
		t.Errorf("continue watching = %v (%v)", resume, err)
	}

	plays, _, err := h.db.History(ctx, store.HistoryFilter{UserID: h.user.ID}, store.Page{})
	if err != nil || len(plays) != 2 {
		t.Fatalf("history = %+v (%v)", plays, err)
	}
	if p := plays[0]; p.ItemID != h.ep || p.Title != "Dinotopia" || p.Subtitle != "S01E01 · Part 1" {
		t.Errorf("newest play = %+v", p)
	}
	if p := plays[1]; p.ItemID != 0 || p.Title != "Long Gone" {
		t.Errorf("a play of something deleted = %+v", p)
	}

	lists, err := h.db.Playlists(ctx, h.user.ID)
	if err != nil || len(lists) != 1 {
		t.Fatalf("playlists = %v (%v)", lists, err)
	}
	entries, _, err := h.db.PlaylistEntries(ctx, h.user.ID, lists[0].ID, store.Page{})
	if err != nil {
		t.Fatal(err)
	}
	var order []int64
	for _, entry := range entries {
		order = append(order, entry.Item.ID)
	}
	if fmt.Sprint(order) != fmt.Sprint([]int64{h.ep, h.films["arrival"], h.ep}) {
		t.Errorf("playlist order = %v", order)
	}

	collections, err := h.db.Collections(ctx)
	if err != nil || len(collections) != 1 {
		t.Fatalf("collections = %v (%v)", collections, err)
	}
	items, _, err := h.db.CollectionItems(ctx, collections[0].ID, store.Page{})
	if err != nil || len(items) != 2 || items[0].ID != h.films["martian"] || items[1].ID != h.show {
		t.Errorf("two libraries' collections of one name hold %v (%v)", items, err)
	}
}

func TestRunningItAgainTakesNothingBack(t *testing.T) {
	h := newHouse(t)
	ctx := context.Background()
	h.run(t)
	// Finished here since.
	if err := h.db.SaveProgress(ctx, domain.Progress{
		UserID: h.user.ID, ItemID: h.films["martian"], Offset: time.Hour, Duration: time.Hour, Watched: true,
	}); err != nil {
		t.Fatal(err)
	}
	again := h.run(t)
	if again.Progress != 0 || again.Plays != 0 || again.Playlists != 0 || again.Kept != 1 || again.Collections != 0 {
		t.Errorf("a second run did %+v", again)
	}
	progress, err := h.db.Progress(ctx, h.user.ID, []int64{h.films["martian"]})
	if err != nil || !progress[h.films["martian"]].Watched {
		t.Errorf("what was watched here was overwritten: %+v (%v)", progress, err)
	}
}

func TestAWrongTokenIsSaidPlainly(t *testing.T) {
	h := newHouse(t)
	h.opts.Token = "nope"
	_, err := importing.Run(context.Background(), h.opts, func(string, int, int) {})
	if err == nil || !strings.Contains(err.Error(), "token") || strings.Contains(err.Error(), "nope") {
		t.Errorf("error = %v", err)
	}
	for _, address := range []string{"", "desktop:32400", "ftp://desktop"} {
		if importing.Check(importing.Options{Address: address, Token: "x"}) == nil {
			t.Errorf("%q was taken for an address", address)
		}
	}
}

func (h *house) item(t *testing.T, id int64) domain.Item {
	t.Helper()
	item, err := h.db.Item(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return *item
}

func (h *house) wantDetails(t *testing.T) {
	t.Helper()
	cache, err := artwork.New(t.TempDir(), 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	h.opts.Household, h.opts.Details, h.opts.Artwork = false, true, cache
}

func TestPostersAndDetailsComeOverOnTheirOwn(t *testing.T) {
	h := newHouse(t)
	h.wantDetails(t)
	ctx := context.Background()
	got := h.run(t)
	if want := (importing.Result{Matched: 3, Missing: 1, Described: 4, Pictures: 5}); got != want {
		t.Errorf("result\n got %+v\nwant %+v", got, want)
	}
	if progress, err := h.db.Progress(ctx, h.user.ID, []int64{h.films["arrival"]}); err != nil || len(progress) != 0 {
		t.Errorf("watch history came over without being asked for: %v (%v)", progress, err)
	}

	film := h.item(t, h.films["arrival"])
	if film.Summary != "Twelve ships." || film.Rating != "PG-13" || film.Studio != "Paramount" ||
		film.ProviderID != "329865" || fmt.Sprint(film.Genres) != "[Drama]" || film.Aired.Year() != 2016 {
		t.Errorf("film = %+v", film)
	}
	for _, key := range []string{film.PosterKey, film.ArtKey} {
		if key == "" || !h.opts.Artwork.Has(key) {
			t.Errorf("picture %q was not kept", key)
		}
	}
	credits, err := h.db.Credits(ctx, film.ID)
	if err != nil || len(credits) != 3 {
		t.Fatalf("credits = %+v (%v)", credits, err)
	}
	for _, credit := range credits {
		if (credit.Name == "Amy Adams") != (credit.Thumb != "") {
			t.Errorf("credit = %+v", credit)
		}
	}

	if other := h.item(t, h.films["martian"]); other.Rating != "" || other.Summary != "Potatoes." {
		t.Errorf("a source was taken for a rating: %+v", other)
	}
	episode := h.item(t, h.ep)
	if episode.PosterKey == "" || episode.ArtKey != "" || episode.Rating != "TV-PG" {
		t.Errorf("episode = %+v", episode)
	}
	if season, show := h.item(t, *episode.ParentID), h.item(t, h.show); show.PosterKey == "" || season.PosterKey != show.PosterKey {
		t.Errorf("the season did not take its series' poster")
	}

	poster, err := h.opts.Artwork.Open(ctx, h.item(t, h.show).PosterKey, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer poster.Close()
	if picture, _ := io.ReadAll(poster); !strings.Contains(string(picture), "clean.jpg") {
		t.Errorf("a poster with badges on it became %q", picture)
	}

	if again := h.run(t); again.Described != 0 || again.Pictures != 0 {
		t.Errorf("a second run did %+v", again)
	}
}

func TestDetailsFillGapsAndReplaceNothing(t *testing.T) {
	h := newHouse(t)
	h.wantDetails(t)
	ctx := context.Background()
	if err := h.db.SaveMetadata(ctx, h.films["arrival"], "7", "Ours.", "our-poster", ""); err != nil {
		t.Fatal(err)
	}
	title := "My Martian"
	if err := h.db.EditItem(ctx, h.films["martian"], store.Edit{Title: &title}); err != nil {
		t.Fatal(err)
	}
	h.run(t)
	if film := h.item(t, h.films["arrival"]); film.Summary != "Ours." || film.PosterKey != "our-poster" ||
		film.ProviderID != "7" || film.ArtKey == "" {
		t.Errorf("film = %+v", film)
	}
	if film := h.item(t, h.films["martian"]); film.Summary != "" {
		t.Errorf("something set by hand was changed: %+v", film)
	}
}

func TestAPictureThatFailsIsAskedForAgain(t *testing.T) {
	h := newHouse(t)
	h.wantDetails(t)
	h.noPictures = true
	if got := h.run(t); got.Lost != 5 || got.Pictures != 0 || got.Described != 4 {
		t.Errorf("without pictures: %+v", got)
	}
	h.noPictures = false
	if got := h.run(t); got.Lost != 0 || got.Pictures != 5 {
		t.Errorf("the next run: %+v", got)
	}
}
