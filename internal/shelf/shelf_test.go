package shelf_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/shelf"
	"github.com/inknironapps/bask-media-server/internal/store"
)

type scans []int64

func (s *scans) ScanLibrary(_ context.Context, id int64) error { *s = append(*s, id); return nil }

type client struct {
	t     *testing.T
	h     http.Handler
	token string
}

func (c client) do(method, path, body string) (int, map[string]any) {
	c.t.Helper()
	r := httptest.NewRequest(method, "/audiobookshelf"+path, strings.NewReader(body))
	if c.token != "" {
		r.Header.Set("Authorization", "Bearer "+c.token)
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

// The order Spokarr does it in: check the address, sign in, make a key, find
// the library, look for a book by its path, tag it and give it chapters.
func TestWhatSpokarrDoes(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "bms.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	owner, err := db.CreateUser(ctx, "riley", true)
	if err != nil {
		t.Fatal(err)
	}
	password, err := db.IssueToken(ctx, owner.ID, "mine")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateSection(ctx, "Films", domain.SectionMovies, []string{"/films"}); err != nil {
		t.Fatal(err)
	}
	section, err := db.CreateSection(ctx, "Audiobooks", domain.SectionAudiobooks, []string{`S:\Audiobooks`})
	if err != nil {
		t.Fatal(err)
	}
	var found []store.Found
	for i := 1; i <= 2; i++ {
		found = append(found, store.Found{
			SectionID: section.ID, Kind: domain.KindTrack, Artist: "Author", Album: "Book", Title: fmt.Sprint("Part ", i), TrackNum: i,
			Path: fmt.Sprintf(`S:\Audiobooks\Author\Book\%d.m4a`, i), Container: "m4a", Duration: 10 * time.Minute, Size: 5,
			Book: &domain.Book{Folder: `S:\Audiobooks\Author\Book`, ASIN: "B0EXAMPLE1", Authors: []string{"Author"}, Series: "Saga", Position: "2"},
		})
	}
	if err := db.NewWriter(0).AddAll(ctx, found); err != nil {
		t.Fatal(err)
	}

	audnexus := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.String() != "/books/B0EXAMPLE1/chapters?region=us" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"runtimeLengthMs":1200000,"chapters":[{"title":"One","startOffsetMs":0}]}`)
	}))
	defer audnexus.Close()

	var asked scans
	c := client{t: t, h: (&shelf.Server{Store: db, Scan: &asked, ChapterSource: audnexus.URL}).Handler()}

	if _, body := c.do("GET", "/status", ""); body["app"] != "audiobookshelf" || body["isInit"] != true {
		t.Fatalf("status %v", body)
	}
	if code, _ := c.do("GET", "/api/libraries", ""); code != 401 {
		t.Errorf("without a key: %d", code)
	}
	for _, wrong := range []string{`{"username":"riley","password":"x"}`, `{"username":"someone","password":"` + password + `"}`} {
		if code, _ := c.do("POST", "/login", wrong); code != 401 {
			t.Errorf("signing in with %s: %d", wrong, code)
		}
	}
	code, body := c.do("POST", "/login", `{"username":"Riley","password":"`+password+`"}`)
	user, _ := body["user"].(map[string]any)
	if code != 200 || user["type"] != "admin" || user["id"] == "" {
		t.Fatalf("signing in: %d %v", code, body)
	}
	c.token = user["accessToken"].(string)
	_, body = c.do("POST", "/api/api-keys", `{"name":"Spokarr","isActive":true,"userId":"1"}`)
	c.token = body["apiKey"].(map[string]any)["apiKey"].(string)
	if c.token == password || c.token == "" {
		t.Fatal("the key should be a token of its own")
	}

	_, body = c.do("GET", "/api/libraries", "")
	libraries := body["libraries"].([]any)
	if len(libraries) != 1 {
		t.Fatalf("only audiobooks are libraries here: %v", libraries)
	}
	library := libraries[0].(map[string]any)
	if folder := library["folders"].([]any)[0].(map[string]any)["fullPath"]; folder != "S:/Audiobooks" || library["mediaType"] != "book" {
		t.Errorf("got %v", library)
	}
	id := library["id"].(string)
	if code, _ = c.do("POST", "/api/libraries/"+id+"/scan", ""); code != 200 || len(asked) != 1 || asked[0] != section.ID {
		t.Errorf("scan: %d, asked for %v", code, asked)
	}

	_, body = c.do("GET", "/api/libraries/"+id+"/items?limit=0&minified=1", "")
	results := body["results"].([]any)
	item := results[0].(map[string]any)
	media := item["media"].(map[string]any)
	if len(results) != 1 || item["path"] != "S:/Audiobooks/Author/Book" || media["numAudioFiles"] != 2.0 ||
		media["metadata"].(map[string]any)["asin"] != "B0EXAMPLE1" || media["metadata"].(map[string]any)["authorName"] != "Author" {
		t.Fatalf("got %v", results)
	}
	at := "/api/items/" + item["id"].(string)
	if code, _ = c.do("POST", at+"/match", `{"provider":"audible","asin":"B0EXAMPLE1"}`); code != 200 {
		t.Errorf("match: %d", code)
	}
	if code, _ = c.do("PATCH", at+"/media", `{"tags":["Requested by riley"]}`); code != 200 {
		t.Errorf("tags: %d", code)
	}
	if _, body = c.do("GET", "/api/search/chapters?asin=B0EXAMPLE1&region=us", ""); body["runtimeLengthMs"] != 1200000.0 {
		t.Errorf("chapters found: %v", body)
	}
	if code, _ = c.do("GET", "/api/search/chapters?asin=../../x&region=us", ""); code != 400 {
		t.Errorf("an id that is not one: %d", code)
	}
	if code, _ = c.do("POST", at+"/chapters", `{"chapters":[{"id":0,"start":0,"end":1200,"title":"All of it"}]}`); code != 200 {
		t.Errorf("setting chapters: %d", code)
	}
	if code, _ = c.do("POST", at+"/chapters", `{"chapters":[{"id":0,"start":9,"end":2,"title":"Backwards"}]}`); code != 400 {
		t.Errorf("a chapter that ends before it starts: %d", code)
	}
	_, body = c.do("GET", at+"?expanded=1", "")
	media = body["media"].(map[string]any)
	if tags := media["tags"].([]any); len(tags) != 1 || tags[0] != "Requested by riley" {
		t.Errorf("tags %v", tags)
	}
	if chapters := media["chapters"].([]any); len(chapters) != 1 || chapters[0].(map[string]any)["end"] != 1200.0 {
		t.Errorf("chapters %v", chapters)
	}
	if files := media["audioFiles"].([]any); len(files) != 2 || files[1].(map[string]any)["index"] != 2.0 {
		t.Errorf("files %v", files)
	}

	// Somebody who is not an administrator can look and nothing else.
	guest, err := db.CreateUser(ctx, "guest", false)
	if err != nil {
		t.Fatal(err)
	}
	if c.token, err = db.IssueToken(ctx, guest.ID, "theirs"); err != nil {
		t.Fatal(err)
	}
	if code, _ = c.do("GET", at, ""); code != 200 {
		t.Errorf("a guest reading: %d", code)
	}
	for _, refused := range [][2]string{{"POST", "/api/api-keys"}, {"GET", "/api/users"}, {"POST", "/api/libraries/" + id + "/scan"}, {"PATCH", at + "/media"}} {
		if code, _ = c.do(refused[0], refused[1], `{}`); code != 403 {
			t.Errorf("a guest was answered %d for %v", code, refused)
		}
	}
}
