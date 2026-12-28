package plexapi_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func rowsOf(t *testing.T, mc map[string]any) map[string][]map[string]any {
	t.Helper()
	out := map[string][]map[string]any{}
	hubs, _ := mc["Hub"].([]any)
	for _, one := range hubs {
		h := one.(map[string]any)
		for _, item := range h["Metadata"].([]any) {
			out[h["hubIdentifier"].(string)] = append(out[h["hubIdentifier"].(string)], item.(map[string]any))
		}
	}
	return out
}

func metadata(mc map[string]any) []map[string]any {
	var out []map[string]any
	rows, _ := mc["Metadata"].([]any)
	for _, one := range rows {
		out = append(out, one.(map[string]any))
	}
	return out
}

func TestTheHomeScreenHasRows(t *testing.T) {
	srv, token, _ := library(t)

	rows := rowsOf(t, get(t, srv, token, "/hubs?count=1"))
	if len(rows["movie.recentlyadded.1"]) != 1 || rows["tv.recentlyadded.2"][0]["type"] != "show" {
		t.Fatalf("a new home screen is %v", rows)
	}
	if _, found := rows["home.continue"]; found {
		t.Error("an empty row was sent")
	}

	show := metadata(get(t, srv, token, "/library/sections/2/all"))[0]
	if show["leafCount"] != 2.0 || show["viewedLeafCount"] != 0.0 {
		t.Errorf("an unwatched show counts %v of %v", show["viewedLeafCount"], show["leafCount"])
	}
	id := show["ratingKey"].(string)
	episodes := metadata(get(t, srv, token, "/library/metadata/"+id+"/grandchildren"))
	if len(episodes) != 2 || episodes[0]["index"] != 1.0 || episodes[0]["grandparentRatingKey"] != id {
		t.Fatalf("the episodes of a show are %v", episodes)
	}

	first, second := episodes[0]["ratingKey"].(string), episodes[1]["ratingKey"].(string)
	call := func(path string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-Plex-Token", token)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s answered %d", path, rec.Code)
		}
	}
	next := func() any {
		t.Helper()
		return metadata(get(t, srv, token, "/library/metadata/"+id+"?includeOnDeck=1"))[0]["OnDeck"].(map[string]any)["Metadata"].(map[string]any)["ratingKey"]
	}
	if next() != first {
		t.Errorf("a series nobody has started goes on with %v", next())
	}
	call("/:/scrobble?key=" + first)
	if next() != second {
		t.Errorf("after the first episode comes %v", next())
	}
	film := metadata(get(t, srv, token, "/library/sections/1/all"))[0]["ratingKey"].(string)
	call("/:/timeline?ratingKey=" + film + "&state=playing&time=600000&duration=6000000")

	rows = rowsOf(t, get(t, srv, token, "/hubs?identifier=home.continue,home.ondeck"))
	if len(rows) != 2 || rows["home.continue"][0]["ratingKey"] != film || rows["home.ondeck"][0]["ratingKey"] != second {
		t.Errorf("after watching, home is %v", rows)
	}
	if got := metadata(get(t, srv, token, "/library/onDeck")); len(got) != 1 || got[0]["ratingKey"] != second {
		t.Errorf("on deck is %v", got)
	}
	rows = rowsOf(t, get(t, srv, token, "/hubs/sections/2"))
	if rows["tv.ondeck.2"] == nil || rows["tv.inprogress.2"] != nil {
		t.Errorf("the television library opens on %v", rows)
	}
	if show = metadata(get(t, srv, token, "/library/sections/2/all"))[0]; show["viewedLeafCount"] != 1.0 {
		t.Errorf("one episode watched counts as %v", show["viewedLeafCount"])
	}
}

// Every row's address has to lead somewhere, and to the same things.
func TestARowLeadsToItsList(t *testing.T) {
	srv, token, _ := library(t)
	for _, page := range []string{"/hubs", "/hubs/sections/1", "/hubs/sections/2"} {
		hubs, _ := get(t, srv, token, page)["Hub"].([]any)
		if len(hubs) == 0 {
			t.Errorf("%s has no rows", page)
		}
		for _, one := range hubs {
			h := one.(map[string]any)
			behind := metadata(get(t, srv, token, h["key"].(string)))
			shown := h["Metadata"].([]any)
			if len(behind) < len(shown) || behind[0]["ratingKey"] != shown[0].(map[string]any)["ratingKey"] {
				t.Errorf("%s: %v shows %v and leads to %v", page, h["title"], shown, behind)
			}
		}
	}
}

func TestLookingBelowTheTopOfALibrary(t *testing.T) {
	srv, token, _ := library(t)
	page := get(t, srv, token, "/library/sections/2/all?type=4&X-Plex-Container-Start=1&X-Plex-Container-Size=1")
	if rows := metadata(page); len(rows) != 1 || rows[0]["type"] != "episode" || page["totalSize"] != 2.0 {
		t.Errorf("the second episode is %v", page)
	}
	show := metadata(get(t, srv, token, "/library/sections/2/all?type=2"))[0]["ratingKey"].(string)
	if rows := metadata(get(t, srv, token, "/library/all?type=3&season.index=1&show.id="+show)); len(rows) != 1 || rows[0]["parentRatingKey"] != show {
		t.Errorf("the first season is %v", rows)
	}
	if rows := metadata(get(t, srv, token, "/library/all?type=3&season.index=9&show.id="+show)); len(rows) != 0 {
		t.Errorf("a ninth season: %v", rows)
	}
}

func TestRowsInXML(t *testing.T) {
	srv, token, _ := library(t)
	req := httptest.NewRequest(http.MethodGet, "/hubs", nil)
	req.Header.Set("X-Plex-Token", token)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if body := rec.Body.String(); !strings.Contains(body, "<Hub ") || !strings.Contains(body, "<Video ") || !strings.Contains(body, "<Directory ") {
		t.Errorf("rows in XML are %s", body)
	}
}

func TestARestrictedAccountSeesOnlyItsRows(t *testing.T) {
	srv, token, db := library(t)
	narrow(t, db, "Movies")
	for name := range rowsOf(t, get(t, srv, token, "/hubs")) {
		if strings.HasPrefix(name, "tv.") {
			t.Errorf("sees the row %s", name)
		}
	}
	if rows := metadata(get(t, srv, token, "/library/all?type=4")); len(rows) != 0 {
		t.Errorf("sees %v", rows)
	}
}
