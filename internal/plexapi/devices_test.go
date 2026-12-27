package plexapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestDevicesAreAskedToUpdateAndStopBeingAskedOnceTheyHave(t *testing.T) {
	srv, token, db := library(t)
	other, err := db.CreateUser(context.Background(), "somebody else", false)
	if err != nil {
		t.Fatal(err)
	}
	otherToken, err := db.IssueToken(context.Background(), other.ID, "their phone")
	if err != nil {
		t.Fatal(err)
	}
	ask := func(method, token, path, body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-Plex-Token", token)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		var decoded map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &decoded)
		return rec.Code, decoded
	}
	see := func(token, id, version string, updatable bool) any {
		t.Helper()
		code, body := ask(http.MethodPut, token, "/bask/devices/"+id,
			`{"name":"`+id+`","platform":"Android","version":"`+version+`","updatable":`+strconv.FormatBool(updatable)+`}`)
		if code != http.StatusOK {
			t.Fatalf("%s answered %d", id, code)
		}
		return body["wanted"]
	}

	if wanted := see(token, "tv", "2.62.0", true); wanted != "" {
		t.Errorf("asked to update to %v before anybody asked", wanted)
	}
	see(token, "phone", "2.63.0", true)
	see(token, "mac", "2.62.0", false)
	see(otherToken, "theirs", "2.62.0", true)

	code, body := ask(http.MethodPost, token, "/bask/devices/update", `{"version":"2.63.0"}`)
	if code != http.StatusOK || len(body["devices"].([]any)) != 3 {
		t.Fatalf("asking answered %d %v", code, body)
	}
	if wanted := see(token, "tv", "2.62.0", true); wanted != "2.63.0" {
		t.Errorf("the television was asked for %v", wanted)
	}
	for _, id := range []string{"phone", "mac"} {
		for _, raw := range body["devices"].([]any) {
			if device := raw.(map[string]any); device["id"] == id && device["wanted"] != nil {
				t.Errorf("%s was asked for %v", id, device["wanted"])
			}
		}
	}
	if wanted := see(otherToken, "theirs", "2.62.0", true); wanted != "" {
		t.Errorf("somebody else's device was asked for %v", wanted)
	}
	if wanted := see(token, "tv", "2.63.0", true); wanted != "" {
		t.Errorf("once updated it is still asked for %v", wanted)
	}

	if code, _ := ask(http.MethodDelete, otherToken, "/bask/devices/tv", ""); code != http.StatusNotFound {
		t.Errorf("somebody else forgetting it answered %d", code)
	}
	if code, _ := ask(http.MethodDelete, token, "/bask/devices/tv", ""); code != http.StatusNoContent {
		t.Errorf("forgetting answered %d", code)
	}
	for _, version := range []string{"", "latest", "https://example.com/x.apk"} {
		if code, _ := ask(http.MethodPut, token, "/bask/devices/x", `{"version":"`+version+`"}`); code != http.StatusBadRequest {
			t.Errorf("version %q answered %d", version, code)
		}
	}
	if code, _ := ask(http.MethodPost, token, "/bask/devices/update", `{"version":"latest"}`); code != http.StatusBadRequest {
		t.Error("a version that is not a number was passed on")
	}

	for i := range 60 {
		see(token, "device"+strconv.Itoa(i), "2.63.0", true)
	}
	if _, body := ask(http.MethodGet, token, "/bask/devices", ""); len(body["devices"].([]any)) != 50 {
		t.Errorf("%d devices are remembered", len(body["devices"].([]any)))
	}
}
