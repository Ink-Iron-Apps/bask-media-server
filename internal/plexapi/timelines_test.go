package plexapi_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/store"
)

func TestATimelineIsTakenAsAPlaylistTheAppCanOpen(t *testing.T) {
	ctx := context.Background()
	server, token, db := library(t)
	sections, err := db.Sections(ctx)
	if err != nil {
		t.Fatal(err)
	}
	films, _, err := db.SectionItems(ctx, sections[0].ID, domain.KindMovie, store.Page{Size: 10})
	if err != nil || len(films) < 2 {
		t.Fatalf("films = %d, %v", len(films), err)
	}
	if _, err := db.SaveTimeline(ctx, store.Timeline{Source: "test:1", Title: "In order", Story: true},
		[][]int64{{films[1].ID}, {films[0].ID}}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveTimeline(ctx, store.Timeline{Source: "test:2", Title: "Nothing of it here"}, nil); err != nil {
		t.Fatal(err)
	}
	call := func(method, path string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("X-Plex-Token", token)
		r.Header.Set("Accept", "application/json")
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, r)
		return w
	}
	type line struct {
		ID, Title, Playlist string
		Story               bool
		Held                int
	}
	offered := func() []line {
		t.Helper()
		var out struct{ Timelines []line }
		w := call("GET", "/bask/timelines")
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return out.Timelines
	}

	before := offered()
	if len(before) != 1 || before[0].Title != "In order" || !before[0].Story || before[0].Held != 2 || before[0].Playlist != "" {
		t.Fatalf("offered = %+v", before)
	}
	var made struct{ Playlist string }
	w := call("POST", "/bask/timelines/"+before[0].ID)
	if err := json.Unmarshal(w.Body.Bytes(), &made); err != nil || made.Playlist == "" {
		t.Fatalf("take = %d %s", w.Code, w.Body)
	}
	if after := offered(); after[0].Playlist != made.Playlist {
		t.Errorf("offered again = %+v, want its playlist %s", after, made.Playlist)
	}
	if w := call("GET", "/playlists/"+made.Playlist); !strings.Contains(w.Body.String(), "In order") {
		t.Errorf("the playlist does not open: %d %s", w.Code, w.Body)
	}
	for _, path := range []string{"/bask/timelines/999", "/bask/timelines/x"} {
		if w := call("POST", path); w.Code != 404 {
			t.Errorf("%s = %d", path, w.Code)
		}
	}
}
