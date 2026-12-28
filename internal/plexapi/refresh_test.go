package plexapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/plexapi"
)

type rescans struct {
	folders   []string
	libraries []int64
}

func (r *rescans) ScanFolder(_ []domain.Section, path string) bool {
	r.folders = append(r.folders, path)
	return true
}

func (r *rescans) ScanLibrary(_ context.Context, id int64) error {
	r.libraries = append(r.libraries, id)
	return nil
}

func answers(srv *plexapi.Server, path string) int {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Accept", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec.Code
}

// The conversation Radarr has through its Plex connection, in its order: the
// version, the libraries and their folders, then the folder that changed.
func TestRadarrCanUseThisAsAPlexServer(t *testing.T) {
	srv, token, _ := library(t)
	scans := &rescans{}
	srv.Rescan, srv.Version = scans, "0.4.0"

	version, _ := get(t, srv, token, "/identity")["version"].(string)
	if !regexp.MustCompile(`^(\d+[.-]){4}`).MatchString(version) {
		t.Fatalf("Radarr cannot read the version %q", version)
	}

	var key, folder string
	for _, row := range get(t, srv, token, "/library/sections")["Directory"].([]any) {
		section := row.(map[string]any)
		if section["type"] == "movie" {
			key = section["key"].(string)
			folder = section["Location"].([]any)[0].(map[string]any)["path"].(string)
		}
	}
	changed := filepath.Join(folder, "Heat (1995)")
	path := "/library/sections/" + key + "/refresh?path=" + url.QueryEscape(changed) + "&X-Plex-Token=" + token
	if code := answers(srv, path); code != http.StatusOK {
		t.Fatalf("refresh answered %d", code)
	}
	if len(scans.folders) != 1 || scans.folders[0] != changed || len(scans.libraries) != 0 {
		t.Fatalf("scanned %+v", scans)
	}

	if code := answers(srv, "/library/sections/"+key+"/refresh?X-Plex-Token="+token); code != http.StatusOK {
		t.Fatalf("a whole library answered %d", code)
	}
	if len(scans.libraries) != 1 {
		t.Fatalf("scanned %+v", scans)
	}
}

func TestOnlyAnAdministratorCanStartAScan(t *testing.T) {
	srv, admin, db := library(t)
	scans := &rescans{}
	srv.Rescan = scans
	user, err := db.CreateUser(context.Background(), "guest", false)
	if err != nil {
		t.Fatal(err)
	}
	guest, err := db.IssueToken(context.Background(), user.ID, "phone")
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]int{
		"/library/sections/1/refresh":                         http.StatusUnauthorized,
		"/library/sections/1/refresh?X-Plex-Token=" + guest:   http.StatusForbidden,
		"/library/sections/999/refresh?X-Plex-Token=" + admin: http.StatusNotFound,
	} {
		if code := answers(srv, path); code != want {
			t.Errorf("%s answered %d, want %d", path, code, want)
		}
	}
	if len(scans.folders)+len(scans.libraries) != 0 {
		t.Fatalf("scanned %+v", scans)
	}
}
