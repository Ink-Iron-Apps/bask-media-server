package web_test

import (
	"context"
	"net/http"
	"strconv"
	"testing"

	"github.com/inknironapps/bask-media-server/internal/store"
)

func TestATimelineBecomesTheViewersOwnPlaylist(t *testing.T) {
	h := newHarness(t)
	h.signIn()
	id, err := h.db.SaveTimeline(context.Background(), store.Timeline{Source: "test:1", Title: "In order"},
		[][]int64{{h.firstEp}, {h.filmID}})
	if err != nil {
		t.Fatal(err)
	}

	_, listed := h.call(http.MethodGet, "/web/api/timelines", nil)
	offered := items(t, listed, "timelines")
	if len(offered) != 1 || offered[0]["held"] != float64(2) || offered[0]["playlist"] != float64(0) {
		t.Fatalf("offered = %v", offered)
	}
	res, made := h.call(http.MethodPost, "/web/api/timelines/"+strconv.FormatInt(id, 10), nil)
	if res.StatusCode != http.StatusOK || made["entries"] != float64(2) || made["kind"] != "video" {
		t.Fatalf("take = %d: %v", res.StatusCode, made)
	}
	_, listed = h.call(http.MethodGet, "/web/api/timelines", nil)
	if offered = items(t, listed, "timelines"); offered[0]["playlist"] != made["id"] {
		t.Fatalf("offered again: %v", offered)
	}
	if res, _ := h.call(http.MethodPost, "/web/api/timelines/999", nil); res.StatusCode != http.StatusNotFound {
		t.Fatalf("one that is not there = %d", res.StatusCode)
	}
}
