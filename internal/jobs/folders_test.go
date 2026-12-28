package jobs_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/jobs"
)

func TestSeveralRequestsForAFolderAreOneScan(t *testing.T) {
	db, section := library(t, 1)
	runner := &jobs.Runner{DB: db, FolderSettle: 30 * time.Millisecond}
	t.Cleanup(runner.Shutdown)

	dir := filepath.Join(section.Roots[0], "Heat (1995)")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Heat (1995).mkv"), make([]byte, 64), 0o644); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		if !runner.ScanFolder([]domain.Section{section}, dir) {
			t.Fatal("a folder of the library was not taken")
		}
	}

	deadline := time.Now().Add(10 * time.Second)
	for len(runner.Jobs()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(runner.Jobs()) == 0 {
		t.Fatal("nothing was scanned")
	}
	job := settled(t, runner, runner.Jobs()[0].ID)
	if job.State != jobs.StateDone || job.Note != "Heat (1995): 1 files, 0 removed" {
		t.Fatalf("job = %+v", job)
	}
	time.Sleep(100 * time.Millisecond)
	if got := len(runner.Jobs()); got != 1 {
		t.Fatalf("twenty requests made %d scans", got)
	}
	// The film that was already on disk was not asked about.
	stats, err := db.Stats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Movies != 1 {
		t.Fatalf("%d films, want only the one in the folder", stats.Movies)
	}
}

func TestAStoppedRunnerTakesNoFolders(t *testing.T) {
	db, section := library(t, 1)
	runner := &jobs.Runner{DB: db, FolderSettle: time.Millisecond}
	runner.Shutdown()
	if runner.ScanFolder([]domain.Section{section}, section.Roots[0]) {
		t.Fatal("a folder was taken by a server that is stopping")
	}
}
