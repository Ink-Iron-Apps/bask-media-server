package admin

import (
	"errors"
	"net/http"

	"github.com/inknironapps/bask-media-server/internal/cloud"
	"github.com/inknironapps/bask-media-server/internal/store"
)

// The owner's own Bask account.
//
// An assertion never makes anybody an administrator. This is the one way a
// Bask account comes to act as one, and it is a decision made here, by an
// administrator who is already signed in, about the account that owns the
// server. What is stored is that account's id, so a server that changes hands
// at the service does not change hands here.

type ownerView struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	Name  string `json:"name"`

	// Username is the account here it signs in as. Empty while it is not
	// tied to an administrator.
	Username string `json:"username"`
}

// owner asks the account service, and answers the request itself when that
// does not work.
func (s *Server) owner(w http.ResponseWriter, r *http.Request) *cloud.Owner {
	if s.Cloud == nil {
		writeError(w, http.StatusNotImplemented, "this server was built without account-service support")
		return nil
	}
	owner, err := s.Cloud.Owner(r.Context())
	if errors.Is(err, cloud.ErrNotLinked) {
		writeError(w, http.StatusConflict, "claim this server first")
		return nil
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return nil
	}
	return owner
}

func (s *Server) cloudOwner(w http.ResponseWriter, r *http.Request) {
	owner := s.owner(w, r)
	if owner == nil {
		return
	}
	out := ownerView{ID: owner.ID, Email: owner.Email, Name: owner.Name}
	user, err := s.DB.UserForCloudSubject(r.Context(), owner.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, "find the owner's account", err)
		return
	}
	if user != nil && user.Admin {
		out.Username = user.Username
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) tieCloudOwner(w http.ResponseWriter, r *http.Request) {
	var body struct {
		// ID is the account the administrator was shown, so what is tied is
		// what they agreed to.
		ID string `json:"id"`
	}
	if !decode(w, r, &body) {
		return
	}
	owner := s.owner(w, r)
	if owner == nil {
		return
	}
	if body.ID != owner.ID {
		writeError(w, http.StatusConflict, "this server has another owner now; look again")
		return
	}
	me := sessionUser(r.Context())
	err := s.DB.TieCloudSubject(r.Context(), me.ID, owner.ID)
	if errors.Is(err, store.ErrSubjectTaken) {
		writeError(w, http.StatusConflict, "that Bask account already has its own account here; delete that one on the Users page first")
		return
	}
	if err != nil {
		s.fail(w, "tie the owner's account", err)
		return
	}
	s.logger().Info("a Bask account now signs in as an administrator", "account", me.Username, "subject", owner.ID)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) untieCloudOwner(w http.ResponseWriter, r *http.Request) {
	owner := s.owner(w, r)
	if owner == nil {
		return
	}
	if err := s.DB.UntieCloudSubject(r.Context(), owner.ID); err != nil {
		s.fail(w, "untie the owner's account", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
