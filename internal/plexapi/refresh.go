package plexapi

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/store"
)

// Rescanner looks at the disk again. Nil on a Server means nothing here can
// start a scan.
type Rescanner interface {
	ScanFolder(sections []domain.Section, path string) bool
	ScanLibrary(ctx context.Context, sectionID int64) error
}

// refresh scans a library, or one folder of it when the request names one.
//
// This is the call Radarr, Sonarr and Lidarr make through their "Plex Media
// Server" connection when they have added, renamed or deleted something, so
// they can be pointed at BMS exactly as they are pointed at Plex.
func (s *Server) refresh(w http.ResponseWriter, r *http.Request) {
	if user := userFrom(r.Context()); user == nil || !user.Admin {
		http.Error(w, "scanning a library needs an administrator's token", http.StatusForbidden)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad library id", http.StatusBadRequest)
		return
	}
	sections, err := s.db(r.Context()).Sections(r.Context())
	if err != nil {
		s.fail(w, "list sections", err)
		return
	}
	for _, section := range sections {
		if section.ID != id {
			continue
		}
		if s.Rescan == nil {
			http.Error(w, "this server cannot scan", http.StatusServiceUnavailable)
			return
		}
		if path := r.URL.Query().Get("path"); path != "" {
			s.Rescan.ScanFolder([]domain.Section{section}, path)
		} else if err := s.Rescan.ScanLibrary(r.Context(), id); errors.Is(err, store.ErrNotFound) {
			break
		} else if err != nil {
			s.fail(w, "start a scan", err)
			return
		}
		// Plex answers with an empty body, and a client that parses one
		// expects a container.
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Error(w, "no such library", http.StatusNotFound)
}

var releaseNumber = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)`)

// plexVersion is this server's version in the shape Plex writes its own:
// four numbers and a build, as in 1.41.3.9314-a0bfb8370.
//
// Programs that talk to Plex parse that shape. Radarr and Sonarr read four
// numbers each followed by a dot or a dash and fail the whole update when
// they are not there, after a connection test that passed. They also refuse
// 1.3.0 outright, for a bug Plex had in it, so BMS must never release one.
func plexVersion(version string) string {
	match := releaseNumber.FindStringSubmatch(version)
	if match == nil {
		return "0.0.0.0-" + version
	}
	return match[1] + "." + match[2] + "." + match[3] + ".0-bms"
}
