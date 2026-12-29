package opensubtitles_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/inknironapps/bask-media-server/internal/opensubtitles"
)

// accounts is a service that hands out a numbered token per sign-in and
// takes only the newest.
type accounts struct {
	signIns, downloads int
	valid              string
	downloadedAs       string
}

func newAccounts(t *testing.T) *accounts {
	t.Helper()
	fake := &accounts{}
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	mux.HandleFunc("POST /login", func(w http.ResponseWriter, r *http.Request) {
		fake.signIns++
		var body struct{ Username, Password string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.Header.Get("Api-Key") == "" || body.Username != "sam" || body.Password != "right" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		fake.valid = fmt.Sprintf("token-%d", fake.signIns)
		// A stranger's host, which must not be followed.
		fmt.Fprintf(w, `{"token":%q,"base_url":"elsewhere.example","user":{"allowed_downloads":20}}`, fake.valid)
	})
	mux.HandleFunc("POST /download", func(w http.ResponseWriter, r *http.Request) {
		fake.downloadedAs = r.Header.Get("Authorization")
		if fake.downloadedAs != "" && fake.downloadedAs != "Bearer "+fake.valid {
			http.Error(w, "expired", http.StatusUnauthorized)
			return
		}
		fake.downloads++
		fmt.Fprintf(w, `{"link":%q,"file_name":"a.srt"}`, server.URL+"/file")
	})
	mux.HandleFunc("GET /file", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Api-Key") != "" {
			t.Error("the file's own host was sent the account")
		}
		fmt.Fprint(w, "text")
	})
	previous := opensubtitles.BaseURL
	opensubtitles.BaseURL = server.URL
	t.Cleanup(func() { opensubtitles.BaseURL = previous; server.Close() })
	return fake
}

func TestDownloadsAreMadeAsTheAccount(t *testing.T) {
	fake := newAccounts(t)
	session := &opensubtitles.Session{}
	for range 3 {
		// A new client each time, as the server makes them.
		client := &opensubtitles.Client{Key: "k", Session: session, Login: opensubtitles.Login{Username: "sam", Password: "right"}}
		if _, _, err := client.Download(context.Background(), 1); err != nil {
			t.Fatal(err)
		}
	}
	if fake.signIns != 1 || fake.downloads != 3 || fake.downloadedAs != "Bearer token-1" {
		t.Fatalf("%d sign-ins, %d downloads as %q", fake.signIns, fake.downloads, fake.downloadedAs)
	}
	if session.Allowed() != 20 {
		t.Fatalf("allowed %d", session.Allowed())
	}
}

func TestATokenThatRanOutIsReplacedOnce(t *testing.T) {
	fake := newAccounts(t)
	client := &opensubtitles.Client{Key: "k", Session: &opensubtitles.Session{}, Login: opensubtitles.Login{Username: "sam", Password: "right"}}
	if err := client.SignIn(context.Background()); err != nil {
		t.Fatal(err)
	}
	fake.valid = "something else"
	if _, _, err := client.Download(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if fake.signIns != 2 || fake.downloads != 1 {
		t.Fatalf("%d sign-ins, %d downloads", fake.signIns, fake.downloads)
	}
}

func TestARefusedPasswordIsSentOnceAndSpendsNothing(t *testing.T) {
	fake := newAccounts(t)
	client := &opensubtitles.Client{Key: "k", Session: &opensubtitles.Session{}, Login: opensubtitles.Login{Username: "sam", Password: "wrong"}}
	for range 3 {
		if _, _, err := client.Download(context.Background(), 1); !errors.Is(err, opensubtitles.ErrSignIn) {
			t.Fatalf("err = %v", err)
		}
	}
	if fake.signIns != 1 || fake.downloads != 0 {
		t.Fatalf("%d sign-ins, %d downloads", fake.signIns, fake.downloads)
	}
	// Corrected, it is asked again.
	client.Login.Password = "right"
	if _, _, err := client.Download(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
}
