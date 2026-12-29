package trakt_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/inknironapps/bask-media-server/internal/metadata/trakt"
)

func TestALinkNamesAListOrIsRefused(t *testing.T) {
	for link, want := range map[string]string{
		"https://trakt.tv/users/sam/lists/star-wars-timeline":       "/users/sam/lists/star-wars-timeline",
		"app.trakt.tv/users/sam/lists/star-wars?sort=rank,asc":      "/users/sam/lists/star-wars",
		"https://trakt.tv/lists/1234":                               "/lists/1234",
		"https://trakt.tv/lists/official/the-arrowverse-collection": "/lists/the-arrowverse-collection",
		"https://trakt.tv/users/sam":                                "",
		"https://example.com/users/sam/lists/x":                     "",
		"https://nottrakt.tv/users/sam/lists/x":                     "",
		"https://trakt.tv/users/../lists/x":                         "",
		"":                                                          "",
	} {
		got, err := trakt.Path(link)
		if got != want || (want == "") != errors.Is(err, trakt.ErrNotAList) {
			t.Errorf("%q = %q, %v", link, got, err)
		}
	}
}

func TestAListIsReadWholeAndInItsOwnersOrder(t *testing.T) {
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("trakt-api-key") != "key" || r.Header.Get("trakt-api-version") != "2" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("X-Pagination-Page-Count", "2")
		switch r.URL.Path + "?" + r.URL.Query().Get("page") {
		case "/users/sam/lists/a?":
			fmt.Fprint(w, `{"name":"A Story"}`)
		case "/users/sam/lists/a/items/movie,show,season,episode?1":
			fmt.Fprint(w, `[{"rank":3,"type":"season","season":{"number":2},"show":{"title":"Show","ids":{"tmdb":9}}},
			 {"rank":1,"type":"movie","movie":{"title":"Film","year":1999,"ids":{"tmdb":7}}}]`)
		case "/users/sam/lists/a/items/movie,show,season,episode?2":
			fmt.Fprint(w, `[{"rank":2,"type":"episode","episode":{"season":0,"number":4},"show":{"title":"Show","ids":{"tmdb":9}}},
			 {"rank":4,"type":"show","show":{"title":"Other","ids":{"tmdb":null}}}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer service.Close()
	key := "key"
	client := &trakt.Client{Endpoint: service.URL, Key: func(context.Context) (string, error) { return key, nil }}

	name, entries, err := client.List(context.Background(), "/users/sam/lists/a")
	if err != nil || name != "A Story" || len(entries) != 4 {
		t.Fatalf("%q %v %v", name, entries, err)
	}
	var names string
	for _, one := range entries {
		names += one.Name + "|"
	}
	if names != "Film (1999)|Show S00E04|Show season 2|Other|" || entries[0].ID != "7" || entries[3].ID != "" {
		t.Fatalf("read %s %+v", names, entries)
	}
	if _, _, err := client.List(context.Background(), "/users/sam/lists/b"); !errors.Is(err, trakt.ErrNoList) {
		t.Errorf("a list that is not there: %v", err)
	}
	key = "wrong"
	if _, _, err := client.List(context.Background(), "/users/sam/lists/a"); !errors.Is(err, trakt.ErrRefused) {
		t.Errorf("a wrong key: %v", err)
	}
	key = ""
	if _, _, err := client.List(context.Background(), "/users/sam/lists/a"); !errors.Is(err, trakt.ErrNoKey) {
		t.Errorf("no key: %v", err)
	}
}
