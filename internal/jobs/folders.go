package jobs

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/scan"
)

// Scanning a folder because something said it changed.
//
// Radarr, Sonarr and Lidarr tell a media server about a folder the moment
// they have put a file in it, and they tell it once per episode: a season
// arriving is twenty requests for the same folder. So a request is noted, the
// folders are gathered until the asking stops for a moment, and one pass
// looks at all of them.

const (
	// folderSettle is how long the gathering waits after the last request.
	folderSettle = 5 * time.Second

	// folderRetry is how long to wait when another scan is running. That
	// scan may already have walked past the folder, so it does not count.
	folderRetry = 20 * time.Second
)

// ScanFolder asks for the folder at path to be looked at soon, in whichever
// of these libraries it could be in. It reports whether any of them could
// hold it.
//
// The answer to the request does not wait for the scan: the program asking
// gives up after a minute or so, and has nothing to do with the result.
func (r *Runner) ScanFolder(sections []domain.Section, path string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopping {
		return false
	}
	matched := false
	for _, section := range sections {
		for _, place := range scan.Locate(section, path) {
			if r.folders == nil {
				r.folders = map[int64]map[scan.Place]struct{}{}
			}
			if r.folders[section.ID] == nil {
				r.folders[section.ID] = map[scan.Place]struct{}{}
			}
			r.folders[section.ID][place] = struct{}{}
			matched = true
		}
	}
	if matched {
		r.scanFoldersIn(r.settle())
	}
	return matched
}

func (r *Runner) settle() time.Duration {
	if r.FolderSettle > 0 {
		return r.FolderSettle
	}
	return folderSettle
}

// scanFoldersIn sets the clock, replacing whatever it was set to. The caller
// holds the lock.
func (r *Runner) scanFoldersIn(wait time.Duration) {
	if r.stopping {
		return
	}
	if r.folderTimer != nil {
		r.folderTimer.Stop()
	}
	r.folderTimer = time.AfterFunc(wait, r.scanFolders)
}

func (r *Runner) scanFolders() {
	r.mu.Lock()
	waiting := len(r.folders)
	r.mu.Unlock()
	if waiting == 0 {
		return
	}
	// The folders are taken when the pass runs rather than here, so a request
	// that arrives in between is not lost.
	_, err := r.launch(context.Background(), KindScan, "changed folders", r.changedFolders)
	if err == nil {
		return
	}
	if !errors.Is(err, ErrBusy) {
		r.logger().Warn("could not scan the folders that changed", "error", err)
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.scanFoldersIn(max(r.settle(), min(folderRetry, 4*r.settle())))
}

func (r *Runner) changedFolders(ctx context.Context, rep report) error {
	r.mu.Lock()
	folders := r.folders
	r.folders = nil
	r.mu.Unlock()

	sections, err := r.DB.Sections(ctx)
	if err != nil {
		return err
	}
	scanner := &scan.Scanner{DB: r.DB, Prober: r.Prober, Log: r.logger(), Artwork: r.Artwork}
	files, removed, looked := 0, 0, 0
	name := ""
	for _, section := range sections {
		var places []scan.Place
		for place := range folders[section.ID] {
			places = append(places, place)
			name = filepath.Base(place.Dir)
		}
		if len(places) == 0 {
			continue
		}
		looked += len(places)
		result, err := scanner.Folders(ctx, section, places)
		files += result.Files
		removed += result.Pruned
		if err != nil {
			return err
		}
	}
	if looked != 1 {
		name = fmt.Sprintf("%d folders", looked)
	}
	rep(fmt.Sprintf("%s: %d files, %d removed", name, files, removed), files, files)
	return nil
}
