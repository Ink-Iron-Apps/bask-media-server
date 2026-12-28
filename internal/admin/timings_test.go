package admin_test

import (
	"net/http"
	"testing"
)

// The page is drawn from lists that are there even when they are empty, and a
// correction that does not exist cannot be taken back.
func TestTheSubtitlePageWithNothingOnIt(t *testing.T) {
	h := newHarness(t)
	if res, _ := h.call(http.MethodGet, "/admin/api/subtitles", nil); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("signed out: %d", res.StatusCode)
	}
	h.signIn(h.adminToken)

	res, page := h.call(http.MethodGet, "/admin/api/subtitles", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d: %v", res.StatusCode, page)
	}
	for _, name := range []string{"wrong", "unrelated"} {
		if list, ok := page[name].([]any); !ok || len(list) != 0 {
			t.Errorf("%s = %v, want an empty list", name, page[name])
		}
	}
	if res, _ := h.call(http.MethodPatch, "/admin/api/subtitles/12", map[string]any{"refused": true}); res.StatusCode != http.StatusNotFound {
		t.Errorf("refusing nothing = %d", res.StatusCode)
	}
}
