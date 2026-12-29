package plexapi

import (
	"net/http"
	"strings"

	"github.com/inknironapps/bask-media-server/internal/cloud"
)

// startSession exchanges an assertion for a token of this server's own.
//
// An assertion is good for one request, so that a stolen one is worth nothing,
// which also means nobody could browse a library with them: a page of posters
// is fifty requests. A client presents one here, once, and holds an ordinary
// device token from then on. That token is in the list on the Users page like
// any other, can be revoked there, and stops working the moment the account is
// suspended. A client whose token is refused asks the account service for
// another assertion and comes back here, with nobody having to do anything.
func (s *Server) startSession(w http.ResponseWriter, r *http.Request) {
	assertion := r.Header.Get(AssertionHeader)
	if assertion == "" {
		s.refuseCloud(w, cloud.ErrNotLinked)
		return
	}
	cred, err := s.CloudCredential(r.Context(), assertion)
	if err != nil {
		s.refuseCloud(w, err)
		return
	}
	label := strings.TrimSpace(r.Header.Get("X-Plex-Device-Name"))
	if label == "" {
		label = "Bask"
	}
	token, err := s.Store.IssueToken(r.Context(), cred.User.ID, clipped(label, 64))
	if err != nil {
		s.fail(w, "issue a token", err)
		return
	}
	answerJSON(w, map[string]any{
		"token":             token,
		"username":          cred.User.Username,
		"admin":             cred.User.Admin,
		"machineIdentifier": s.MachineID,
		"name":              s.friendlyName(r.Context()),
	})
}
