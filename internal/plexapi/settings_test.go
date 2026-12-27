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

func TestSettingsAreSharedByAnAccountsDevicesAndNobodyElse(t *testing.T) {
	srv, token, db := library(t)
	ctx := context.Background()
	other, err := db.CreateUser(ctx, "somebody else", false)
	if err != nil {
		t.Fatal(err)
	}
	otherToken, err := db.IssueToken(ctx, other.ID, "their phone")
	if err != nil {
		t.Fatal(err)
	}

	ask := func(method, token, body string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(method, "/bask/settings", strings.NewReader(body))
		req.Header.Set("X-Plex-Token", token)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec.Code, strings.TrimSpace(rec.Body.String())
	}

	if code, _ := ask(http.MethodGet, "", ""); code != http.StatusUnauthorized {
		t.Errorf("without a token it answered %d", code)
	}
	if code, body := ask(http.MethodGet, token, ""); code != http.StatusOK || body != `{"settings":{}}` {
		t.Errorf("before anything is saved: %d %s", code, body)
	}
	for _, body := range []string{
		`{"settings":{"seek_time_small":10,"hide_spoilers":true,"language":null}}`,
		// A second device changes one thing, and the others are left alone.
		`{"settings":{"seek_time_small":15}}`,
	} {
		if code, answer := ask(http.MethodPut, token, body); code != http.StatusNoContent {
			t.Fatalf("saving answered %d %s", code, answer)
		}
	}
	if _, body := ask(http.MethodGet, token, ""); body != `{"settings":{"hide_spoilers":true,"language":null,"seek_time_small":15}}` {
		t.Errorf("shared settings = %s", body)
	}
	if _, body := ask(http.MethodGet, otherToken, ""); body != `{"settings":{}}` {
		t.Errorf("another account can see %s", body)
	}

	many := map[string]int{}
	for i := range 501 {
		many["key"+strconv.Itoa(i)] = i
	}
	full, _ := json.Marshal(map[string]any{"settings": many})
	for want, body := range map[int]string{
		http.StatusBadRequest:            `{"settings":`,
		http.StatusRequestEntityTooLarge: string(full),
	} {
		if code, _ := ask(http.MethodPut, token, body); code != want {
			t.Errorf("a bad save answered %d, want %d", code, want)
		}
	}
	if code, _ := ask(http.MethodPut, token, `{"settings":{"":1}}`); code != http.StatusBadRequest {
		t.Errorf("a nameless setting answered %d", code)
	}
	if _, body := ask(http.MethodGet, token, ""); strings.Contains(body, "key1") {
		t.Error("a refused save was partly kept")
	}
}
