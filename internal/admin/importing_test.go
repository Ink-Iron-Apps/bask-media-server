package admin_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAnImportIsAJobAndItsRefusalsSayWhy(t *testing.T) {
	h := newHarness(t)
	body := map[string]any{"address": "http://plex", "token": "x", "userId": h.viewerID}
	if res, _ := h.call(http.MethodPost, "/admin/api/import/plex", body); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("signed out, an import answered %d", res.StatusCode)
	}
	h.signIn(h.adminToken)

	plex := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"MediaContainer":{}}`))
	}))
	defer plex.Close()
	for want, change := range map[int]map[string]any{
		http.StatusNotFound:            {"address": plex.URL, "token": "x", "userId": 9999},
		http.StatusUnprocessableEntity: {"address": "plex", "token": "x", "userId": h.viewerID},
	} {
		if res, _ := h.call(http.MethodPost, "/admin/api/import/plex", change); res.StatusCode != want {
			t.Errorf("%v answered %d, want %d", change, res.StatusCode, want)
		}
	}

	body["address"] = plex.URL
	res, started := h.call(http.MethodPost, "/admin/api/import/plex", body)
	if res.StatusCode != http.StatusAccepted || started["target"] != "kitchen-tv" {
		t.Fatalf("starting answered %d %v", res.StatusCode, started)
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if job, found := h.runner.Job(int64(started["id"].(float64))); found && !job.Running() {
			if job.State != "done" {
				t.Errorf("job = %+v", job)
			}
			return
		}
	}
	t.Error("the import never finished")
}
