package plexapi_test

import (
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestAPageOfNothingIsACount(t *testing.T) {
	srv, token, _ := library(t)
	for path, total := range map[string]float64{"/library/sections/1/all?": 2, "/library/sections/2/all?type=4&": 2} {
		mc := get(t, srv, token, path+"X-Plex-Container-Start=0&X-Plex-Container-Size=0")
		if len(metadata(mc)) != 0 || mc["totalSize"] != total {
			t.Errorf("%s answered %v", path, mc)
		}
	}
	if rows := metadata(get(t, srv, token, "/library/sections/1/all")); len(rows) != 2 {
		t.Errorf("without a size came %d", len(rows))
	}
}

func TestAnswersArePackedForWhoeverCanUnpackThem(t *testing.T) {
	srv, token, _ := library(t)
	ask := func(encoding string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/library/sections/1/all", nil)
		req.Header.Set("X-Plex-Token", token)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Accept-Encoding", encoding)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}
	for _, encoding := range []string{"", "identity", "gzip;q=0", "br"} {
		if rec := ask(encoding); rec.Header().Get("Content-Encoding") != "" || !json.Valid(rec.Body.Bytes()) {
			t.Errorf("%q was sent %q", encoding, rec.Header().Get("Content-Encoding"))
		}
	}
	rec := ask("br, gzip")
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatal("not packed")
	}
	open, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.NewDecoder(open).Decode(&out); err != nil {
		t.Fatal(err)
	}
}

func TestFilesAreLookedAtWhenAsked(t *testing.T) {
	srv, token, _ := library(t)
	film := metadata(get(t, srv, token, "/library/sections/1/all"))[0]["ratingKey"].(string)
	file := func(query string) map[string]any {
		t.Helper()
		item := metadata(get(t, srv, token, "/library/metadata/"+film+query))[0]
		return item["Media"].([]any)[0].(map[string]any)["Part"].([]any)[0].(map[string]any)
	}
	if _, said := file("")["exists"]; said {
		t.Error("the file was looked at without being asked")
	}
	there := file("?checkFiles=1")
	if there["exists"] != true || there["accessible"] != true {
		t.Errorf("a file that is there is %v", there)
	}
	if err := os.Remove(there["file"].(string)); err != nil {
		t.Fatal(err)
	}
	if gone := file("?checkFiles=1"); gone["exists"] != false || gone["accessible"] != false {
		t.Errorf("a file that is gone is %v", gone)
	}
}
