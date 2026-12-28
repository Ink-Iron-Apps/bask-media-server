package admin

import (
	"errors"
	"net/http"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/store"
)

// The subtitle files that were not in time: the ones that have been moved,
// each with a way to take that back, and the ones that belong to something
// else, which only another file can fix.

// timedLimit keeps the page a page. The counts above it are of everything.
const timedLimit = 500

type timedView struct {
	ID       int64   `json:"id"`
	ItemID   int64   `json:"itemId"`
	Title    string  `json:"title"`
	Within   string  `json:"within,omitempty"`
	Language string  `json:"language,omitempty"`
	Path     string  `json:"path"`
	DelayMS  int64   `json:"delayMs"`
	Speed    float64 `json:"speed"`
	Refused  bool    `json:"refused"`
}

func (s *Server) listTimings(w http.ResponseWriter, r *http.Request) {
	counts, err := s.DB.TimingCounts(r.Context())
	if err != nil {
		s.fail(w, "count subtitle timings", err)
		return
	}
	out := map[string]any{"counts": counts}
	for name, verdict := range map[string]domain.TimingVerdict{
		"wrong": domain.TimingWrong, "unrelated": domain.TimingUnrelated,
	} {
		found, err := s.DB.TimedSubtitles(r.Context(), verdict, timedLimit)
		if err != nil {
			s.fail(w, "list subtitle timings", err)
			return
		}
		views := make([]timedView, 0, len(found))
		for _, sub := range found {
			views = append(views, timedView{
				ID: sub.ID, ItemID: sub.ItemID, Title: sub.Title, Within: sub.Within,
				Language: sub.Language, Path: sub.Path,
				DelayMS: sub.Delay.Milliseconds(), Speed: sub.Speed, Refused: sub.Refused,
			})
		}
		out[name] = views
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) refuseTiming(w http.ResponseWriter, r *http.Request) {
	id, ok := idFrom(w, r)
	if !ok {
		return
	}
	var body struct {
		Refused bool `json:"refused"`
	}
	if !decode(w, r, &body) {
		return
	}
	err := s.DB.RefuseTiming(r.Context(), id, body.Refused)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such subtitle")
		return
	}
	if err != nil {
		s.fail(w, "refuse a subtitle timing", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
