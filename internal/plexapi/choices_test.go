package plexapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/plexapi"
)

func put(t *testing.T, srv *plexapi.Server, token, path string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, path, nil)
	req.Header.Set("X-Plex-Token", token)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec.Code
}

// selectedCodecs is the codec of every subtitle marked selected on an item.
func selectedCodecs(t *testing.T, srv *plexapi.Server, token string, itemID int64) []string {
	t.Helper()
	item := firstMetadata(t, get(t, srv, token, "/library/metadata/"+itoa(itemID)))
	var out []string
	for _, media := range item["Media"].([]any) {
		for _, part := range media.(map[string]any)["Part"].([]any) {
			streams, _ := part.(map[string]any)["Stream"].([]any)
			for _, raw := range streams {
				if stream := raw.(map[string]any); stream["selected"] == true && stream["streamType"] == 3.0 {
					out = append(out, stream["codec"].(string))
				}
			}
		}
	}
	return out
}

func TestASubtitleChoiceIsRememberedPerAccountAndAcrossARescan(t *testing.T) {
	srv, token, db := library(t)
	ctx := context.Background()
	movie := findMovie(t, db, "Arrival")
	parts, err := db.Parts(ctx, movie.ID)
	if err != nil || len(parts) == 0 {
		t.Fatalf("parts = %v (%v)", parts, err)
	}
	part := parts[0].ID
	scanned := []domain.Subtitle{
		{StreamIndex: 2, Codec: "subrip", Language: "fre", Default: true},
		{StreamIndex: 3, Codec: "ass", Language: "eng"},
	}
	idOf := func(codec string) int64 {
		t.Helper()
		subs, err := db.Subtitles(ctx, []int64{movie.ID})
		if err != nil {
			t.Fatal(err)
		}
		for _, sub := range subs[movie.ID] {
			if sub.Codec == codec {
				return sub.ID
			}
		}
		t.Fatalf("no %s subtitle", codec)
		return 0
	}
	if err := db.ReplaceSubtitles(ctx, movie.ID, part, scanned); err != nil {
		t.Fatal(err)
	}
	// English is what an account reads until it says otherwise.
	if got := selectedCodecs(t, srv, token, movie.ID); len(got) != 1 || got[0] != "ass" {
		t.Fatalf("selected before anybody chose: %v", got)
	}

	path := "/library/parts/" + itoa(part) + "?allParts=1&subtitleStreamID="
	before := idOf("subrip")
	if code := put(t, srv, token, path+itoa(before)); code != http.StatusOK {
		t.Fatalf("choosing answered %d", code)
	}

	// A scan rewrites the rows, in whatever order it finds them.
	if err := db.ReplaceSubtitles(ctx, movie.ID, part, []domain.Subtitle{scanned[1], scanned[0]}); err != nil {
		t.Fatal(err)
	}
	if idOf("subrip") == before {
		t.Fatal("the rescan did not renumber the rows, so this proves nothing")
	}
	if got := selectedCodecs(t, srv, token, movie.ID); len(got) != 1 || got[0] != "subrip" {
		t.Errorf("after a rescan selected = %v, want the one chosen", got)
	}

	other, err := db.CreateUser(ctx, "guest", false)
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := db.Subtitles(ctx, []int64{movie.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SelectSubtitles(ctx, other.ID, theirs); err != nil {
		t.Fatal(err)
	}
	for _, sub := range theirs[movie.ID] {
		if sub.Selected != (sub.Codec == "ass") {
			t.Errorf("another account sees the choice: %+v", sub)
		}
	}

	if code := put(t, srv, token, path+"0"); code != http.StatusOK {
		t.Fatalf("turning them off answered %d", code)
	}
	if got := selectedCodecs(t, srv, token, movie.ID); len(got) != 0 {
		t.Errorf("turned off, but selected = %v", got)
	}
}

func TestASubtitleChoiceThatMakesNoSenseIsRefused(t *testing.T) {
	srv, token, db := library(t)
	ctx := context.Background()
	arrival, martian := findMovie(t, db, "Arrival"), findMovie(t, db, "The Martian")
	mine, err := db.Parts(ctx, arrival.ID)
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := db.Parts(ctx, martian.ID)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := db.AddSubtitle(ctx, martian.ID, theirs[0].ID, domain.Subtitle{StreamIndex: 2, Codec: "subrip"})
	if err != nil {
		t.Fatal(err)
	}
	part := "/library/parts/" + itoa(mine[0].ID)
	for path, want := range map[string]int{
		part + "?subtitleStreamID=" + itoa(sub.ID): http.StatusNotFound,
		part + "?subtitleStreamID=x":               http.StatusBadRequest,
		part:                                       http.StatusBadRequest,
		part + "?audioStreamID=1":                  http.StatusNotFound,
		part + "?audioStreamID=x":                  http.StatusBadRequest,
		"/library/parts/99999?subtitleStreamID=0":  http.StatusNotFound,
	} {
		if code := put(t, srv, token, path); code != want {
			t.Errorf("PUT %s = %d, want %d", path, code, want)
		}
	}
}

func TestSeveralItemsAreAnsweredTogether(t *testing.T) {
	srv, token, db := library(t)
	arrival, martian := findMovie(t, db, "Arrival"), findMovie(t, db, "The Martian")
	body := get(t, srv, token, "/library/metadata/"+itoa(martian.ID)+",99999,"+itoa(arrival.ID))
	found, _ := body["Metadata"].([]any)
	if len(found) != 2 {
		t.Fatalf("got %d items, want the two that exist", len(found))
	}
	if title := found[0].(map[string]any)["title"]; title != "The Martian" {
		t.Errorf("first is %v, want the order asked for", title)
	}
}
