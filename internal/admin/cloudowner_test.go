package admin_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/inknironapps/bask-media-server/internal/cloud"
	"github.com/inknironapps/bask-media-server/internal/store"
)

// owned claims the harness's server and has the account service say who it
// belongs to.
func owned(t *testing.T, h *harness) {
	t.Helper()
	fake := newAccountService(t)
	members := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/servers/server-1/members" {
			fake.server.Config.Handler.ServeHTTP(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer server-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"members": []map[string]any{
			{"id": "guest-1", "email": "guest@example.com", "name": "Guest", "owner": false},
			{"id": "owner-1", "email": "rae@example.com", "name": "Rae", "owner": true},
		}})
	}))
	t.Cleanup(members.Close)
	h.panel.Cloud = &cloud.Service{Values: h.db, HTTP: members.Client()}
	h.signIn(h.adminToken)
	if res, body := h.call(http.MethodPost, "/admin/api/cloud/claim", map[string]any{
		"issuer": members.URL, "token": "claim-abc",
	}); res.StatusCode != http.StatusOK {
		t.Fatalf("claim: status %d, body %v", res.StatusCode, body)
	}
}

func TestTheOwnersBaskAccountIsTiedToTheAdministrator(t *testing.T) {
	h := newHarness(t)
	owned(t, h)
	ctx := context.Background()

	_, before := h.call(http.MethodGet, "/admin/api/cloud/owner", nil)
	if before["email"] != "rae@example.com" || before["username"] != "" {
		t.Fatalf("owner before tying: %v", before)
	}

	// They signed in to Bask first, so an empty account is waiting for them.
	waiting, err := h.db.CreateCloudUser(ctx, "owner-1", "Rae", "rae@example.com")
	if err != nil {
		t.Fatal(err)
	}

	if res, body := h.call(http.MethodPut, "/admin/api/cloud/owner", map[string]any{"id": "guest-1"}); res.StatusCode != http.StatusConflict {
		t.Fatalf("tying somebody who is not the owner: status %d, body %v", res.StatusCode, body)
	}
	if res, body := h.call(http.MethodPut, "/admin/api/cloud/owner", map[string]any{"id": "owner-1"}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("tie: status %d, body %v", res.StatusCode, body)
	}

	user, err := h.db.UserForCloudSubject(ctx, "owner-1")
	if err != nil || user.Username != "admin" || !user.Admin || !user.Active {
		t.Fatalf("the owner signs in as %+v, %v", user, err)
	}
	if _, err := h.db.User(ctx, waiting.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the empty waiting account is still there: %v", err)
	}
	_, after := h.call(http.MethodGet, "/admin/api/cloud/owner", nil)
	if after["username"] != "admin" {
		t.Fatalf("owner after tying: %v", after)
	}

	if res, _ := h.call(http.MethodDelete, "/admin/api/cloud/owner", nil); res.StatusCode != http.StatusNoContent {
		t.Fatalf("untie: status %d", res.StatusCode)
	}
	if _, err := h.db.UserForCloudSubject(ctx, "owner-1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("still tied: %v", err)
	}
}

func TestTyingLeavesAnAccountThatHasBeenUsedAlone(t *testing.T) {
	h := newHarness(t)
	owned(t, h)
	ctx := context.Background()

	used, err := h.db.CreateCloudUser(ctx, "owner-1", "Rae", "rae@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.db.SetUserActive(ctx, used.ID, true); err != nil {
		t.Fatal(err)
	}
	if res, body := h.call(http.MethodPut, "/admin/api/cloud/owner", map[string]any{"id": "owner-1"}); res.StatusCode != http.StatusConflict {
		t.Fatalf("status %d, body %v", res.StatusCode, body)
	}
	if _, err := h.db.User(ctx, used.ID); err != nil {
		t.Fatalf("their account went: %v", err)
	}
}

// The next service this server joins says who a subject is, so none may find
// an administrator already waiting under an id it can sign for.
func TestUnlinkingUntiesAdministrators(t *testing.T) {
	h := newHarness(t)
	owned(t, h)
	if res, _ := h.call(http.MethodPut, "/admin/api/cloud/owner", map[string]any{"id": "owner-1"}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("tie: status %d", res.StatusCode)
	}
	if res, _ := h.call(http.MethodDelete, "/admin/api/cloud", nil); res.StatusCode != http.StatusNoContent {
		t.Fatalf("unlink: status %d", res.StatusCode)
	}
	if _, err := h.db.UserForCloudSubject(context.Background(), "owner-1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("an administrator is still tied: %v", err)
	}
}

func TestThePlayerShowsTheAdminPagesWhereThereIsOne(t *testing.T) {
	h := newHarness(t)
	h.panel.Player = "/web/"
	ask := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.panel.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	if got := ask("/admin/"); got.Code != http.StatusFound || got.Header().Get("Location") != "/web/#/manage/overview" {
		t.Fatalf("status %d, sent to %q", got.Code, got.Header().Get("Location"))
	}
	if got := ask("/admin/?inside=1"); got.Code != http.StatusOK {
		t.Fatalf("the player could not fetch the pages: status %d", got.Code)
	}
}

// Bask manages the server it plays from with the token it already holds.
func TestAnAdministratorsTokenManagesWithoutASession(t *testing.T) {
	h := newHarness(t)
	ask := func(method, token string, page bool) int {
		req := httptest.NewRequest(method, "/admin/api/session", nil)
		if method == http.MethodPost {
			req = httptest.NewRequest(method, "/admin/api/cloud/claim", nil)
		}
		req.Header.Set("X-Plex-Token", token)
		if page {
			req.Header.Set("X-BMS-Admin", "1")
		}
		rec := httptest.NewRecorder()
		h.panel.Handler().ServeHTTP(rec, req)
		return rec.Code
	}
	if got := ask(http.MethodGet, h.adminToken, false); got != http.StatusOK {
		t.Errorf("an administrator: status %d", got)
	}
	if got := ask(http.MethodPost, h.adminToken, false); got != http.StatusForbidden {
		t.Errorf("a change without the page's header: status %d", got)
	}
	// Asked more often than the limit on guesses, which it must not trip.
	for range 8 {
		if got := ask(http.MethodGet, h.viewerToken, false); got != http.StatusForbidden {
			t.Fatalf("a viewer: status %d", got)
		}
	}
	for range 5 {
		if got := ask(http.MethodGet, "nonsense", false); got != http.StatusUnauthorized {
			t.Fatalf("a guess: status %d", got)
		}
	}
	if got := ask(http.MethodGet, "nonsense", false); got != http.StatusTooManyRequests {
		t.Errorf("guessing on: status %d", got)
	}
}
