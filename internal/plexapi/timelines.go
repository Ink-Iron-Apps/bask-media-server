package plexapi

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/inknironapps/bask-media-server/internal/store"
)

// Timelines for Bask: a whole universe in one order, which Plex has nothing
// like. Taking one makes an ordinary playlist, so listing them and taking one
// is all there is to it.

type timelineJSON struct {
	ID    string `json:"id"`
	Title string `json:"title"`

	// Story means the order it happens in, and not the order it came out in.
	Story bool `json:"story"`
	Held  int  `json:"held"`

	// Playlist is this account's own copy, and empty without one.
	Playlist string `json:"playlist,omitempty"`
}

func (s *Server) timelines(w http.ResponseWriter, r *http.Request) {
	all, err := s.db(r.Context()).Timelines(r.Context(), userFrom(r.Context()).ID)
	if err != nil {
		s.fail(w, "list timelines", err)
		return
	}
	out := make([]timelineJSON, 0, len(all))
	for _, one := range all {
		// One this account can see nothing of is not mentioned.
		if one.Held == 0 {
			continue
		}
		line := timelineJSON{ID: strconv.FormatInt(one.ID, 10), Title: one.Title, Story: one.Story, Held: one.Held}
		if one.PlaylistID != 0 {
			line.Playlist = strconv.FormatInt(one.PlaylistID, 10)
		}
		out = append(out, line)
	}
	answerJSON(w, map[string]any{"timelines": out})
}

func (s *Server) takeTimeline(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	made, err := s.db(r.Context()).PlaylistFromTimeline(r.Context(), userFrom(r.Context()).ID, id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, "make a playlist of a timeline", err)
		return
	}
	answerJSON(w, map[string]string{"playlist": strconv.FormatInt(made.ID, 10)})
}
