package admin

import (
	"errors"
	"net/http"

	"github.com/inknironapps/bask-media-server/internal/metadata/trakt"
	"github.com/inknironapps/bask-media-server/internal/store"
)

// Timelines, which the library offers and each account takes or leaves. Only
// the offering is here: a playlist made from one belongs to whoever made it.

type timelineView struct {
	ID      int64    `json:"id"`
	Title   string   `json:"title"`
	Story   bool     `json:"story"`
	Held    int      `json:"held"`
	Missing []string `json:"missing"`
}

func (s *Server) listTimelines(w http.ResponseWriter, r *http.Request) {
	all, err := s.DB.Timelines(r.Context(), 0)
	if err != nil {
		s.fail(w, "list timelines", err)
		return
	}
	out := make([]timelineView, 0, len(all))
	for _, one := range all {
		out = append(out, timelineView{ID: one.ID, Title: one.Title, Story: one.Story, Held: one.Held, Missing: one.Missing})
	}
	writeJSON(w, http.StatusOK, out)
}

// addTimeline makes one of a list somebody arranged on Trakt.
func (s *Server) addTimeline(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Link string `json:"link"`
	}
	if !decode(w, r, &body) {
		return
	}
	id, err := s.Jobs.AddStory(r.Context(), body.Link)
	switch {
	case errors.Is(err, trakt.ErrNotAList):
		writeError(w, http.StatusBadRequest, err.Error())
		return
	case errors.Is(err, trakt.ErrNoKey), errors.Is(err, trakt.ErrRefused), errors.Is(err, trakt.ErrNoList):
		writeError(w, http.StatusConflict, err.Error())
		return
	case err != nil:
		s.logger().Warn("could not add a timeline", "error", err)
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) deleteTimeline(w http.ResponseWriter, r *http.Request) {
	id, ok := idFrom(w, r)
	if !ok {
		return
	}
	if err := s.DB.DeleteTimeline(r.Context(), id); errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such timeline")
		return
	} else if err != nil {
		s.fail(w, "delete timeline", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
