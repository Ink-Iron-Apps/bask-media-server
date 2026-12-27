package fromplex_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/fromplex"
	"github.com/inknironapps/bask-media-server/internal/scan"
	"github.com/inknironapps/bask-media-server/internal/store"
)

type house struct {
	db    *store.DB
	user  domain.User
	films map[string]int64
	show  int64
	ep    int64
	opts  fromplex.Options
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
			{"ratingKey":"1","type":"movie","viewCount":2,"lastViewedAt":1700000000,"duration":6000000,"userRating":10,` + file(arrival) + `},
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
		body, found := answers[r.URL.Path]
		if !found {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprintf(w, `{"MediaContainer":{%s}}`, body)
	}))
	t.Cleanup(plex.Close)
	h.opts = fromplex.Options{DB: db, Address: plex.URL + "/", Token: "secret", User: *user}
	return h
}

func (h *house) run(t *testing.T) fromplex.Result {
	t.Helper()
	result, err := fromplex.Run(context.Background(), h.opts, func(string, int, int) {})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestEverythingComesOver(t *testing.T) {
	h := newHouse(t)
	ctx := context.Background()
	got := h.run(t)
	want := fromplex.Result{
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
	_, err := fromplex.Run(context.Background(), h.opts, func(string, int, int) {})
	if err == nil || !strings.Contains(err.Error(), "token") || strings.Contains(err.Error(), "nope") {
		t.Errorf("error = %v", err)
	}
	for _, address := range []string{"", "desktop:32400", "ftp://desktop"} {
		if fromplex.Check(fromplex.Options{Address: address, Token: "x"}) == nil {
			t.Errorf("%q was taken for an address", address)
		}
	}
}
