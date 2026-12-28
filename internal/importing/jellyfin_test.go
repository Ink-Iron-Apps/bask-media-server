package importing_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/inknironapps/bask-media-server/internal/importing"
	"github.com/inknironapps/bask-media-server/internal/store"
)

// newJellyfinHouse is the same library beside a Jellyfin server, or an Emby.
func newJellyfinHouse(t *testing.T, emby bool) *house {
	t.Helper()
	h := newHouse(t)
	path := func(id int64) string {
		parts, err := h.db.Parts(context.Background(), id)
		if err != nil || len(parts) == 0 {
			t.Fatalf("no file for %d: %v", id, err)
		}
		quoted, _ := json.Marshal(parts[0].Path)
		return string(quoted)
	}
	const user = "u1"
	items := "/Items"
	info := `{"Id":"s1","ProductName":"Jellyfin Server"}`
	if emby {
		items, info = "/Users/"+user+"/Items", `{"Id":"s1"}`
	}
	arrival := `{"Id":"a1","Name":"Arrival","Type":"Movie","Path":` + path(h.films["arrival"]) + `,"RunTimeTicks":60000000000,
		"UserData":{"Played":true,"PlayCount":2,"IsFavorite":true,"LastPlayedDate":"2023-11-14T22:13:20.0000000Z"}}`
	episode := `{"Id":"e1","Name":"Part 1","Type":"Episode","SeasonId":"s1","SeriesId":"d1","SeriesName":"Dinotopia",
		"ParentIndexNumber":1,"IndexNumber":1,"Path":` + path(h.ep) + `,"UserData":{"Played":false,"PlayCount":1}}`
	lists := map[string]string{
		"Movie,Video": arrival + `,{"Id":"m1","Name":"The Martian","Type":"Movie","MediaSources":[{"Path":` + path(h.films["martian"]) + `}],
			"RunTimeTicks":80000000000,"UserData":{"PlayCount":1,"PlaybackPositionTicks":6000000000,"LastPlayedDate":"2023-11-14T22:20:00Z"}}`,
		"Episode":  episode + `,{"Id":"e2","Name":"Unaired","Type":"Episode","LocationType":"Virtual"}`,
		"Audio":    "",
		"Playlist": `{"Id":"p1","Name":"Order","Type":"Playlist"}`,
		"BoxSet":   `{"Id":"b1","Name":"Best","Type":"BoxSet"}`,
	}
	described := map[string]string{
		"a1": `{"Id":"a1","Type":"Movie","Overview":"Twelve ships.","OfficialRating":"PG-13","PremiereDate":"2016-11-11T00:00:00.0000000Z",
			"Genres":["Drama"],"Studios":[{"Name":"Paramount","Id":7}],"ProviderIds":{"Tmdb":"329865","Imdb":"tt2543164"},
			"ImageTags":{"Primary":"x"},"BackdropImageTags":["y"],
			"People":[{"Id":"h1","Name":"Amy Adams","Role":"Louise Banks","Type":"Actor","PrimaryImageTag":"z"},{"Id":"h2","Name":"Denis Villeneuve","Type":"Director"}]}`,
		"m1": `{"Id":"m1","Type":"Movie"}`, "d1": `{"Id":"d1","Type":"Series","Overview":"Dinosaurs."}`,
		"s1": `{"Id":"s1","Type":"Season"}`, "e1": `{"Id":"e1","Type":"Episode"}`,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if r.Method != http.MethodGet {
			t.Errorf("%s %s: an import must not change anything", r.Method, r.URL.Path)
		}
		if strings.Contains(r.URL.RawQuery, "secret") {
			t.Error("the key was put in the address")
		}
		if r.Header.Get("X-Emby-Token") != "secret" || !strings.Contains(r.Header.Get("Authorization"), `Token="secret"`) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		list := func(things ...string) {
			fmt.Fprintf(w, `{"Items":[%s],"TotalRecordCount":%d}`, strings.Join(things, ","), len(things))
		}
		switch {
		case r.URL.Path == "/System/Info/Public":
			fmt.Fprint(w, info)
		case r.URL.Path == "/Users":
			fmt.Fprint(w, `[{"Id":"u0","Name":"Guest","Policy":{}},{"Id":"`+user+`","Name":"Owner","Policy":{"IsAdministrator":true}}]`)
		case strings.HasSuffix(r.URL.Path, "/Images/Primary"), strings.HasSuffix(r.URL.Path, "/Images/Backdrop/0"):
			fmt.Fprint(w, "\xff\xd8\xff"+r.URL.Path)
		case r.URL.Path == "/Playlists/p1/Items":
			list(`{"Id":"e1"}`, `{"Id":"gone"}`, `{"Id":"a1"}`)
		case r.URL.Path != items || !emby && query.Get("UserId") != user:
			w.WriteHeader(http.StatusNotFound)
		case query.Get("ParentId") == "b1":
			list(`{"Id":"m1"}`, `{"Id":"d1"}`)
		case query.Has("Ids"):
			var found []string
			for _, id := range strings.Split(query.Get("Ids"), ",") {
				found = append(found, described[id])
			}
			list(found...)
		case query.Get("Filters") == "IsPlayed":
			list(arrival)
		default:
			fmt.Fprintf(w, `{"Items":[%s],"TotalRecordCount":0}`, lists[query.Get("IncludeItemTypes")])
		}
	}))
	t.Cleanup(server.Close)
	h.opts.From, h.opts.Address = importing.FromJellyfin, server.URL
	return h
}

func TestJellyfinAndEmbyComeOver(t *testing.T) {
	for name, emby := range map[string]bool{"Jellyfin": false, "Emby": true} {
		t.Run(name, func(t *testing.T) {
			h := newJellyfinHouse(t, emby)
			h.wantDetails(t)
			h.opts.Household = true
			ctx := context.Background()
			got := h.run(t)
			want := importing.Result{
				Matched: 3, Progress: 2, Plays: 1, Favourites: 1, Playlists: 1, Collections: 1, Dropped: 1,
				Described: 2, Pictures: 3,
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
				t.Errorf("a film half seen came over as %+v", p)
			}
			if p, found := progress[h.ep]; found {
				t.Errorf("an episode that was only started has %+v", p)
			}
			plays, _, err := h.db.History(ctx, store.HistoryFilter{UserID: h.user.ID}, store.Page{})
			if err != nil || len(plays) != 1 || plays[0].Client != name || plays[0].ItemID != h.films["arrival"] {
				t.Errorf("history = %+v (%v)", plays, err)
			}

			collections, err := h.db.Collections(ctx)
			if err != nil || len(collections) != 1 {
				t.Fatalf("collections = %v (%v)", collections, err)
			}
			items, _, err := h.db.CollectionItems(ctx, collections[0].ID, store.Page{})
			if err != nil || len(items) != 2 || items[1].ID != h.show {
				t.Errorf("the collection holds %v (%v)", items, err)
			}

			film := h.item(t, h.films["arrival"])
			if film.Summary != "Twelve ships." || film.Rating != "PG-13" || film.Studio != "Paramount" ||
				film.ProviderID != "329865" || film.Aired.Year() != 2016 || film.PosterKey == "" || film.ArtKey == "" {
				t.Errorf("film = %+v", film)
			}
			credits, err := h.db.Credits(ctx, film.ID)
			if err != nil || len(credits) != 2 {
				t.Errorf("credits = %+v (%v)", credits, err)
			}
			if again := h.run(t); again.Progress+again.Plays+again.Playlists+again.Collections+again.Described+again.Pictures != 0 {
				t.Errorf("a second run did %+v", again)
			}
		})
	}
}

func TestTheAccountToReadIsChosen(t *testing.T) {
	h := newJellyfinHouse(t, false)
	h.opts.Theirs = "Nobody"
	if _, err := importing.Run(context.Background(), h.opts, func(string, int, int) {}); err == nil || !strings.Contains(err.Error(), "Nobody") {
		t.Errorf("an account that is not there: %v", err)
	}
	h.opts.Theirs, h.opts.Token = "owner", "nope"
	if _, err := importing.Run(context.Background(), h.opts, func(string, int, int) {}); err == nil || strings.Contains(err.Error(), "nope") {
		t.Errorf("a wrong key: %v", err)
	}
	h.opts.Token = "secret"
	h.run(t)
}
