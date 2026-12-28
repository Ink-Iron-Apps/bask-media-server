package admin

import (
	"errors"
	"net/http"

	"github.com/inknironapps/bask-media-server/internal/importing"
	"github.com/inknironapps/bask-media-server/internal/jobs"
	"github.com/inknironapps/bask-media-server/internal/store"
)

// startImport brings over what another server knows: what has been
// watched, how far into things people are, the lists somebody made, and the
// posters and details.
//
// The token is used for this one job and never stored, so asking again means
// typing it again.
func (s *Server) startImport(from importing.From) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { s.runImport(w, r, from) }
}

func (s *Server) runImport(w http.ResponseWriter, r *http.Request, from importing.From) {
	var body struct {
		Address string `json:"address"`
		Token   string `json:"token"`
		UserID  int64  `json:"userId"`

		// Theirs is whose watching it is over there, for a Jellyfin or Emby
		// server. The first administrator unless it says.
		Theirs string `json:"theirs"`

		// Both unless told otherwise.
		Household *bool `json:"household"`
		Details   *bool `json:"details"`
	}
	if !decode(w, r, &body) {
		return
	}
	household, details := body.Household == nil || *body.Household, body.Details == nil || *body.Details
	if !household && !details {
		writeError(w, http.StatusBadRequest, "choose something to bring over")
		return
	}
	user, err := s.DB.User(r.Context(), body.UserID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such account")
		return
	}
	if err != nil {
		s.fail(w, "read account", err)
		return
	}
	job, err := s.Jobs.StartImport(r.Context(), importing.Options{
		From: from, Theirs: body.Theirs,
		Address: body.Address, Token: body.Token, User: *user, Household: household, Details: details,
	})
	switch {
	case errors.Is(err, jobs.ErrBusy):
		writeError(w, http.StatusConflict, "an import is already running")
	case errors.Is(err, jobs.ErrUnavailable):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	case err != nil:
		s.fail(w, "start import", err)
	default:
		writeJSON(w, http.StatusAccepted, job)
	}
}
