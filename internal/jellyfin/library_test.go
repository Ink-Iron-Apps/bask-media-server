package jellyfin_test

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/jellyfin"
)

type rescan struct {
	path     string
	sections int
}

type rescans struct {
	folders   []rescan
	libraries []int64
}

func (r *rescans) ScanFolder(sections []domain.Section, path string) bool {
	r.folders = append(r.folders, rescan{path, len(sections)})
	return true
}

func (r *rescans) ScanLibrary(_ context.Context, id int64) error {
	r.libraries = append(r.libraries, id)
	return nil
}

func updates(paths ...any) map[string]any {
	var list []map[string]any
	for _, path := range paths {
		list = append(list, map[string]any{"Path": path, "UpdateType": "Created"})
	}
	return map[string]any{"Updates": list}
}

func TestTheArrsCanUseThisAsAJellyfinServer(t *testing.T) {
	server, token, db := library(t)
	scans := &rescans{}
	server.Rescan = scans
	c := call{t, server, token}

	// Their Test button.
	if got := c.json("/System/Configuration"); got["ServerName"] != "BMS test" {
		t.Fatalf("configuration = %v", got)
	}

	// Sonarr looks the series up first, in its own capitalisation.
	found := c.json("/Items?recursive=true&includeItemTypes=Series&fields=Path,ProviderIds&years=1998")
	if found["TotalRecordCount"] != float64(1) {
		t.Fatalf("asked for series, got %v", found)
	}

	sections, err := db.Sections(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	inside := sections[0].Roots[0] + "/Heat (1995)"
	res, body := c.do(http.MethodPost, "/Library/Media/Updated", updates(inside, "/media/P/TV/Thor", "music", nil))
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("updated answered %d %s", res.StatusCode, body)
	}
	if len(scans.folders) != 4 {
		t.Fatalf("scanned %+v", scans.folders)
	}
	if scans.folders[0] != (rescan{inside, 1}) {
		t.Errorf("a folder of one library was scanned as %+v", scans.folders[0])
	}
	if scans.folders[1] != (rescan{"/media/P/TV/Thor", len(sections)}) {
		t.Errorf("a path from elsewhere was scanned as %+v", scans.folders[1])
	}

	if res, _ := c.do(http.MethodPost, "/Library/Refresh", nil); res.StatusCode != http.StatusNoContent {
		t.Fatalf("refresh answered %d", res.StatusCode)
	}
	if len(scans.libraries) != 1 || scans.libraries[0] != 0 {
		t.Fatalf("scanned %+v", scans.libraries)
	}
}

func TestAKeyThatCannotScanFailsTheTestButton(t *testing.T) {
	server, _, db := library(t)
	server.Rescan = &rescans{}
	user, err := db.CreateUser(context.Background(), "guest", false)
	if err != nil {
		t.Fatal(err)
	}
	guest, err := db.IssueToken(context.Background(), user.ID, "phone")
	if err != nil {
		t.Fatal(err)
	}
	for token, want := range map[string]int{"wrong": http.StatusUnauthorized, guest: http.StatusForbidden} {
		if res, _ := (call{t, server, token}).do(http.MethodGet, "/System/Configuration", nil); res.StatusCode != want {
			t.Errorf("answered %d, want %d", res.StatusCode, want)
		}
	}
}

func TestLibraryPathsStayWithPlex(t *testing.T) {
	// /library is the whole of the Plex API: claiming it here would take
	// every Plex client's library away.
	if prefixes := jellyfin.Prefixes(); slices.Contains(prefixes, "/library/") || !slices.Contains(prefixes, "/Library/") {
		t.Fatalf("prefixes = %v", prefixes)
	}
}
