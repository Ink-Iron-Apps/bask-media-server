package admin_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/inknironapps/bask-media-server/internal/opensubtitles"
	"github.com/inknironapps/bask-media-server/internal/store"
)

// An account is saved only once the service has agreed to it, and its
// password never comes back out.
func TestASubtitleAccountIsCheckedBeforeItIsSaved(t *testing.T) {
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Username, Password string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path != "/login" || body.Password != "right-one" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"token":"t","base_url":"api.opensubtitles.com","user":{"allowed_downloads":20}}`)
	}))
	defer service.Close()
	previous := opensubtitles.BaseURL
	opensubtitles.BaseURL = service.URL
	defer func() { opensubtitles.BaseURL = previous }()

	h := newHarness(t)
	h.signIn(h.adminToken)
	searching(t, h)
	stored := func(key string) string {
		value, err := h.db.ServerValue(context.Background(), key)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	const path = "/admin/api/subtitles/account"

	res, _ := h.call(http.MethodPut, path, map[string]any{"username": "sam", "password": "wrong-one"})
	if res.StatusCode != http.StatusBadRequest || stored(store.KeySubtitleUser) != "" || stored(store.KeySubtitlePassword) != "" {
		t.Fatalf("a refused account: %d, stored %q", res.StatusCode, stored(store.KeySubtitleUser))
	}

	res, said := h.call(http.MethodPut, path, map[string]any{"username": " sam ", "password": "right-one"})
	if res.StatusCode != http.StatusOK || said["downloads"] != float64(20) || stored(store.KeySubtitlePassword) != "right-one" {
		t.Fatalf("a good account: %d %v", res.StatusCode, said)
	}
	_, settings := h.call(http.MethodGet, "/admin/api/settings", nil)
	if settings["subtitleUser"] != "sam" || strings.Contains(fmt.Sprint(settings), "right-one") {
		t.Fatalf("settings = %v", settings)
	}

	res, _ = h.call(http.MethodDelete, path, nil)
	if res.StatusCode != http.StatusNoContent || stored(store.KeySubtitleUser) != "" || stored(store.KeySubtitlePassword) != "" {
		t.Fatalf("forgetting it: %d", res.StatusCode)
	}
}
