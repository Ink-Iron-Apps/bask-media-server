package jobs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inknironapps/bask-media-server/internal/cloud"
	"github.com/inknironapps/bask-media-server/internal/metadata/tmdb"
	"github.com/inknironapps/bask-media-server/internal/store"
)

func TestBasksServiceStandsInForAKeyOnlyWhereItMay(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "bms.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	set := func(key, value string) {
		t.Helper()
		if err := db.SetServerValue(ctx, key, value); err != nil {
			t.Fatal(err)
		}
	}
	link := func(issuer string) string {
		return `{"issuer":"` + issuer + `","serverId":"s1","secret":"the-secret"}`
	}
	provider := TMDBProvider(db, "", 1)

	if _, err := provider(ctx); err == nil {
		t.Error("no key and no service gave a provider")
	}
	set(store.KeySharedMetadata, "on")
	if _, err := provider(ctx); err == nil || !strings.Contains(err.Error(), "linked") {
		t.Errorf("a server with no account: %v", err)
	}
	set(cloud.LinkKey, link("https://accounts.somebody.example"))
	if _, err := provider(ctx); err == nil {
		t.Error("another service's secret would have been sent to Bask")
	}

	var got http.Header
	var asked string
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/3/search") {
			got, asked = r.Header, r.URL.String()
		}
		_, _ = w.Write([]byte(`{"results":[{"id":7,"title":"Arrival","release_date":"2016-11-11"}]}`))
	}))
	defer service.Close()
	was := tmdb.SharedURL
	tmdb.SharedURL = service.URL + "/3"
	defer func() { tmdb.SharedURL = was }()

	set(cloud.LinkKey, link(cloud.BaskIssuer))
	client, err := provider(ctx)
	if err != nil {
		t.Fatal(err)
	}
	match, err := client.Movie(ctx, "Arrival", 2016)
	if err != nil || match.ProviderID != "7" {
		t.Fatalf("match = %+v (%v)", match, err)
	}
	if got.Get("X-Bask-Server") != "s1" || got.Get("Authorization") != "Bearer the-secret" || strings.Contains(asked, "the-secret") {
		t.Errorf("asked %q with %v", asked, got)
	}
	http.DefaultClient.CloseIdleConnections()
}

func TestAShelfIsCalledWhatItHolds(t *testing.T) {
	for from, want := range map[string]string{
		"Batman in film": "Batman", "Jack Ryan film series": "Jack Ryan", "Bourne franchise": "Bourne",
		"Thor Collection": "Thor", "The Dark Knight trilogy": "The Dark Knight trilogy", "Films": "Films",
	} {
		if got := plainName(from); got != want {
			t.Errorf("%q became %q, want %q", from, got, want)
		}
	}
}
