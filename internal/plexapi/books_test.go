package plexapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/store"
)

func TestAudiobooksOverHTTP(t *testing.T) {
	ctx := context.Background()
	server, token, db := library(t)
	section, err := db.CreateSection(ctx, "Audiobooks", domain.SectionAudiobooks, []string{"/books"})
	if err != nil {
		t.Fatal(err)
	}
	var found []store.Found
	for i := 1; i <= 2; i++ {
		found = append(found, store.Found{
			SectionID: section.ID, Kind: domain.KindTrack, Artist: "Author", Album: "Book", Title: fmt.Sprint("Part ", i),
			TrackNum: i, Path: fmt.Sprintf("/books/Author/Book/%d.m4a", i), Container: "m4a", Duration: 10 * time.Minute,
			Book: &domain.Book{Folder: "/books/Author/Book", Narrators: []string{"Reader"}, Series: "Saga", Position: "2"},
		})
	}
	if err := db.NewWriter(0).AddAll(ctx, found); err != nil {
		t.Fatal(err)
	}

	call := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("X-Plex-Token", token)
		r.Header.Set("Accept", "application/json")
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, r)
		return w
	}
	type book struct {
		Key, Title, Author, Series, SeriesPosition string
		Narrators                                  []string
		DurationMs, PlaceMs                        int64
		Finished                                   bool
		Files                                      []struct {
			Key, PartKey string
			StartMs      int64
		}
		Chapters []struct {
			Title          string
			StartMs, EndMs int64
		}
	}
	list := func(path string) []book {
		t.Helper()
		var out struct{ Books []book }
		w := call("GET", path, "")
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		return out.Books
	}

	if w := call("GET", "/library/sections", ""); strings.Count(w.Body.String(), `"baskBooks":true`) != 1 {
		t.Errorf("one library should be marked as audiobooks: %s", w.Body)
	}
	all := list(fmt.Sprintf("/bask/books?section=%d", section.ID))
	if len(all) != 1 || all[0].Author != "Author" || all[0].Series != "Saga" || all[0].SeriesPosition != "2" ||
		all[0].DurationMs != 1200000 || all[0].Narrators[0] != "Reader" {
		t.Fatalf("got %+v", all)
	}
	if got := list("/bask/books/listening"); len(got) != 0 {
		t.Errorf("nothing has been started: %+v", got)
	}

	page := "/bask/books/" + all[0].Key
	var one book
	if err := json.Unmarshal(call("GET", page, "").Body.Bytes(), &one); err != nil {
		t.Fatal(err)
	}
	if len(one.Files) != 2 || one.Files[1].StartMs != 600000 || len(one.Chapters) != 2 || one.Chapters[1].EndMs != 1200000 {
		t.Fatalf("got %+v", one)
	}

	// What an ordinary client says about the second file is a place in the book.
	call("GET", "/:/timeline?state=playing&time=60000&duration=600000&ratingKey="+one.Files[1].Key, "")
	if got := list("/bask/books/listening"); len(got) != 1 || got[0].PlaceMs != 660000 {
		t.Errorf("got %+v, want one book at 660000", got)
	}
	if w := call("PUT", page+"/place", `{"placeMs":300000}`); w.Code != http.StatusNoContent {
		t.Errorf("saving a place: %d %s", w.Code, w.Body)
	}
	if got := list("/bask/books/listening"); got[0].PlaceMs != 300000 {
		t.Errorf("got %+v, want 300000", got)
	}
	call("PUT", page+"/place", `{"placeMs":300000,"finished":true}`)
	if got := list("/bask/books"); !got[0].Finished || len(list("/bask/books/listening")) != 0 {
		t.Errorf("got %+v, want finished", got)
	}
	for path, want := range map[string]int{"/bask/books/999999": 404, "/bask/books/" + one.Files[0].Key: 404, "/bask/books/x": 400} {
		if w := call("GET", path, ""); w.Code != want {
			t.Errorf("%s answered %d, want %d", path, w.Code, want)
		}
	}
	if w := call("PUT", page+"/place", `{"placeMs":-5}`); w.Code != 400 {
		t.Errorf("a place before the start answered %d", w.Code)
	}
}
