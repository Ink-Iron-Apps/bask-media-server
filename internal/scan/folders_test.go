package scan_test

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/scan"
	"github.com/inknironapps/bask-media-server/internal/store"
)

type shelf struct {
	t       *testing.T
	root    string
	db      *store.DB
	section domain.Section
	scanner *scan.Scanner
}

func newShelf(t *testing.T, films ...string) *shelf {
	t.Helper()
	ctx := context.Background()
	s := &shelf{t: t, root: filepath.Join(t.TempDir(), "Movies")}
	for _, film := range films {
		s.write(film)
	}
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "bms.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	section, err := db.CreateSection(ctx, "Films", domain.SectionMovies, []string{s.root})
	if err != nil {
		t.Fatal(err)
	}
	s.db, s.section, s.scanner = db, *section, &scan.Scanner{DB: db, Workers: 2}
	if _, err := s.scanner.Section(ctx, s.section); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *shelf) write(film string) {
	s.t.Helper()
	dir := filepath.Join(s.root, film)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, film+".mkv"), make([]byte, 64), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

func (s *shelf) remove(film string) {
	s.t.Helper()
	if err := os.RemoveAll(filepath.Join(s.root, film)); err != nil {
		s.t.Fatal(err)
	}
}

func (s *shelf) look(path string) scan.Result {
	s.t.Helper()
	result, err := s.scanner.Folders(context.Background(), s.section, scan.Locate(s.section, path))
	if err != nil {
		s.t.Fatal(err)
	}
	return result
}

func (s *shelf) holds(want ...string) {
	s.t.Helper()
	items, _, err := s.db.SectionItems(context.Background(), s.section.ID, domain.KindMovie, store.Page{Size: 50})
	if err != nil {
		s.t.Fatal(err)
	}
	var got []string
	for _, it := range items {
		got = append(got, it.Title)
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, "|") != strings.Join(want, "|") {
		s.t.Fatalf("the library holds %v, want %v", got, want)
	}
}

func TestAFolderScanAddsWhatArrivedAndTouchesNothingElse(t *testing.T) {
	s := newShelf(t, "Arrival (2016)", "Thor (2011)")
	s.write("Heat (1995)")
	// Gone from the disk, and not what was asked about.
	s.remove("Thor (2011)")

	result := s.look(filepath.Join(s.root, "Heat (1995)"))

	if result.Files != 1 || result.Pruned != 0 {
		t.Fatalf("looked at %d files and removed %d", result.Files, result.Pruned)
	}
	s.holds("Arrival", "Heat", "Thor")
}

func TestAFolderScanRemovesWhatWasDeleted(t *testing.T) {
	s := newShelf(t, "Arrival (2016)", "Thor (2011)", "Thor (2011) Extended")
	s.remove("Thor (2011)")

	s.look(filepath.Join(s.root, "Thor (2011)"))

	// The folder whose name merely starts the same is another film.
	items, _, err := s.db.SectionItems(context.Background(), s.section.ID, domain.KindMovie, store.Page{Size: 50})
	if err != nil {
		t.Fatal(err)
	}
	parts := 0
	for _, it := range items {
		parts += len(it.Parts)
	}
	if parts != 2 {
		t.Fatalf("%d files left, want the two that are still there", parts)
	}
}

func TestAPathFromAnotherMachineIsFoundByItsFolder(t *testing.T) {
	s := newShelf(t, "Arrival (2016)")
	for _, path := range []string{
		"/media/P/movies/Heat (1995)",
		`P:\movies\Heat (1995)`,
		"/media/P/movies/Heat (1995)/Heat (1995).mkv",
	} {
		s.write("Heat (1995)")
		s.look(path)
		s.holds("Arrival", "Heat")
		s.remove("Heat (1995)")
		s.look(path)
		s.holds("Arrival")
	}
}

func TestAMissingDriveDoesNotEmptyTheLibrary(t *testing.T) {
	s := newShelf(t, "Arrival (2016)")
	if err := os.Rename(s.root, s.root+".unplugged"); err != nil {
		t.Fatal(err)
	}
	s.look(filepath.Join(s.root, "Arrival (2016)"))
	s.holds("Arrival")
}

func TestAPathCannotLeaveTheLibrary(t *testing.T) {
	section := domain.Section{Kind: domain.SectionMovies, Roots: []string{filepath.FromSlash("/srv/films")}}
	for _, path := range []string{"", "  ", "/", "..", "/srv/films/..", "/srv/films/../../etc", "/srv/films-old/x"} {
		for _, place := range scan.Locate(section, path) {
			if !strings.HasPrefix(place.Dir, section.Roots[0]+string(filepath.Separator)) {
				t.Errorf("%q would scan %s", path, place.Dir)
			}
		}
	}
}
