package admin

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/inknironapps/bask-media-server/internal/cloud"
	"github.com/inknironapps/bask-media-server/internal/store"
)

type invitationView struct {
	Email     string    `json:"email"`
	Sections  []int64   `json:"sections"`
	CreatedAt time.Time `json:"createdAt"`
}

func (s *Server) cloudInvitations(w http.ResponseWriter, r *http.Request) {
	invites, err := s.DB.Invites(r.Context())
	if err != nil {
		s.fail(w, "list invitations", err)
		return
	}
	out := make([]invitationView, 0, len(invites))
	for _, invite := range invites {
		out = append(out, invitationView{Email: invite.Email, Sections: invite.Sections, CreatedAt: invite.CreatedAt})
	}
	writeJSON(w, http.StatusOK, out)
}

// inviteToCloud makes a link for somebody and remembers which libraries they
// get, so that accepting it is the last thing anybody has to do.
func (s *Server) inviteToCloud(w http.ResponseWriter, r *http.Request) {
	if s.Cloud == nil {
		writeError(w, http.StatusNotImplemented, "this server was built without account-service support")
		return
	}
	var body struct {
		Email    string  `json:"email"`
		Sections []int64 `json:"sections"`
	}
	if !decode(w, r, &body) {
		return
	}
	email := strings.TrimSpace(body.Email)
	if email == "" {
		writeError(w, http.StatusBadRequest, "an invitation needs an email address")
		return
	}
	// An empty list is stored as "everything", so it cannot also be how
	// nothing is asked for.
	if len(body.Sections) == 0 {
		writeError(w, http.StatusBadRequest, "choose at least one library")
		return
	}
	sections, ok := s.knownSections(w, r, body.Sections)
	if !ok {
		return
	}

	// The link first: libraries saved for an invitation that was never made
	// would sit in the list as somebody who has not answered.
	invitation, err := s.Cloud.Invite(r.Context(), email)
	if errors.Is(err, cloud.ErrNotLinked) {
		writeError(w, http.StatusConflict, "claim this server before inviting anybody")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if err := s.DB.SaveInvite(r.Context(), email, sections); err != nil {
		s.fail(w, "save the invitation", err)
		return
	}
	writeJSON(w, http.StatusCreated, invitation)
}

func (s *Server) withdrawInvitation(w http.ResponseWriter, r *http.Request) {
	err := s.DB.DeleteInvite(r.Context(), r.PathValue("email"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such invitation")
		return
	}
	if err != nil {
		s.fail(w, "withdraw the invitation", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
