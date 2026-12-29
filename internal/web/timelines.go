package web

import (
	"errors"
	"net/http"

	"github.com/inknironapps/bask-media-server/internal/store"
)

// Timelines on offer, and the button that makes one somebody's own playlist.

type timelineView struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Story bool   `json:"story"`
	Held  int    `json:"held"`

	// Playlist is this account's own copy, and zero without one.
	Playlist int64 `json:"playlist"`
}

func (s *Server) timelines(w http.ResponseWriter, r *http.Request) {
	all, err := s.db(r.Context()).Timelines(r.Context(), userFrom(r.Context()).ID)
	if err != nil {
		s.fail(w, "list timelines", err)
		return
	}
	out := make([]timelineView, 0, len(all))
	for _, one := range all {
		// One this account can see nothing of is not mentioned.
		if one.Held == 0 {
			continue
		}
		out = append(out, timelineView{ID: one.ID, Title: one.Title, Story: one.Story, Held: one.Held, Playlist: one.PlaylistID})
	}
	writeJSON(w, http.StatusOK, map[string]any{"timelines": out})
}

func (s *Server) takeTimeline(w http.ResponseWriter, r *http.Request) {
	id, ok := idFrom(w, r)
	if !ok {
		return
	}
	made, err := s.db(r.Context()).PlaylistFromTimeline(r.Context(), userFrom(r.Context()).ID, id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such timeline")
		return
	}
	if err != nil {
		s.fail(w, "make a playlist of a timeline", err)
		return
	}
	writeJSON(w, http.StatusOK, playlistView{ID: made.ID, Title: made.Title, Kind: string(made.Kind), Entries: made.Entries})
}
