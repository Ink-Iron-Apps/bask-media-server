package jellyfin

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/scan"
)

// Rescanner looks at the disk again. Nil on a Server means nothing here can
// start a scan.
type Rescanner interface {
	ScanFolder(sections []domain.Section, path string) bool
	ScanLibrary(ctx context.Context, sectionID int64) error
}

// What Radarr, Sonarr and Lidarr call through their "Emby / Jellyfin"
// connection. The key they are given is a BMS token, and it has to be an
// administrator's: the first request below is the one their Test button
// makes, so a key that could not start a scan is refused there rather than
// the first time a film arrives.

// administrator wraps a handler only an administrator may use.
func administrator(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if user := userFrom(r.Context()); user == nil || !user.Admin {
			http.Error(w, "this needs an administrator's token", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func (s *Server) configuration(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ServerName":               s.friendlyName(r.Context()),
		"IsStartupWizardCompleted": true,
	})
}

func (s *Server) refreshLibraries(w http.ResponseWriter, r *http.Request) {
	if s.Rescan == nil {
		http.Error(w, "this server cannot scan", http.StatusServiceUnavailable)
		return
	}
	if err := s.Rescan.ScanLibrary(r.Context(), 0); err != nil {
		s.fail(w, "start a scan", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// maxUpdates bounds a list of changed folders. A program with more to say
// than this wants a scan of everything.
const maxUpdates = 1 << 20

func (s *Server) mediaUpdated(w http.ResponseWriter, r *http.Request) {
	if s.Rescan == nil {
		http.Error(w, "this server cannot scan", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Updates []struct {
			Path string `json:"Path"`
		} `json:"Updates"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxUpdates)).Decode(&body); err != nil {
		http.Error(w, "that is not a list of updates", http.StatusBadRequest)
		return
	}
	sections, err := s.db(r.Context()).Sections(r.Context())
	if err != nil {
		s.fail(w, "list sections", err)
		return
	}
	for _, update := range body.Updates {
		// Lidarr sends the kind of library where the folder should be.
		if strings.EqualFold(strings.TrimSpace(update.Path), "music") {
			for _, section := range sections {
				if section.Kind != domain.SectionMusic {
					continue
				}
				for _, root := range section.Roots {
					s.Rescan.ScanFolder([]domain.Section{section}, root)
				}
			}
			continue
		}
		s.Rescan.ScanFolder(owners(sections, update.Path), update.Path)
	}
	w.WriteHeader(http.StatusNoContent)
}

// owners are the libraries a path is inside, or all of them when it is inside
// none: this request does not say which library it means, and a path the
// sender sees under another address has to be looked for.
func owners(sections []domain.Section, path string) []domain.Section {
	for _, section := range sections {
		if scan.Holds(section, path) {
			return []domain.Section{section}
		}
	}
	return sections
}

// queryNames are the parameters this server reads, spelled its way.
var queryNames = []string{
	"Filters", "Ids", "IncludeItemTypes", "Limit", "Name", "ParentId", "Person",
	"Recursive", "SearchTerm", "SeasonId", "SortBy", "SortOrder", "StartIndex",
	"Studios", "Tags", "Genres",
}

// normaliseQuery answers to a parameter however it is capitalised, as
// Jellyfin does. Unread, `includeItemTypes=Movie` is a request for films
// answered with everything. What was sent is kept beside it.
func normaliseQuery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		changed := false
		for _, name := range queryNames {
			if query.Has(name) {
				continue
			}
			for sent, values := range query {
				if strings.EqualFold(sent, name) {
					query[name] = values
					changed = true
					break
				}
			}
		}
		if changed {
			r = r.Clone(r.Context())
			r.URL.RawQuery = query.Encode()
		}
		next.ServeHTTP(w, r)
	})
}
