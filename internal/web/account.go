package web

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/inknironapps/bask-media-server/internal/cloud"
	"github.com/inknironapps/bask-media-server/internal/cloudauth"
	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/httpsession"
	"github.com/inknironapps/bask-media-server/internal/store"
)

// Two ways in that ask for no token: a Bask account, and the app opening this
// site for somebody it already knows.

// Accounts is the account service, as far as signing in to a page needs it.
type Accounts interface {
	StartSignIn(ctx context.Context) (*cloud.SignIn, error)
	FinishSignIn(ctx context.Context, ticket string) (string, error)
	Link(ctx context.Context) (*cloud.Link, error)
}

// signInOptions says whether a Bask account works here, so the page only
// offers one where it does.
func (s *Server) signInOptions(w http.ResponseWriter, r *http.Request) {
	linked := false
	if s.Accounts != nil && s.Resolve != nil {
		link, err := s.Accounts.Link(r.Context())
		linked = err == nil && link != nil
	}
	writeJSON(w, http.StatusOK, map[string]bool{"account": linked})
}

func (s *Server) startAccountSignIn(w http.ResponseWriter, r *http.Request) {
	if !fromPage(w, r) {
		return
	}
	if s.Accounts == nil {
		writeError(w, http.StatusNotFound, "this server is not linked to Bask accounts")
		return
	}
	started, err := s.Accounts.StartSignIn(r.Context())
	if errors.Is(err, cloud.ErrNotLinked) {
		writeError(w, http.StatusNotFound, "this server is not linked to Bask accounts")
		return
	}
	if err != nil {
		s.logger().Warn("could not start a Bask account sign-in", "error", err)
		writeError(w, http.StatusBadGateway, "the Bask account service did not answer; try again in a minute")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"code": started.Code, "ticket": started.Ticket, "page": started.Page,
		"interval": int(started.Interval.Seconds()), "expiresIn": int(started.ExpiresIn.Seconds()),
	})
}

func (s *Server) finishAccountSignIn(w http.ResponseWriter, r *http.Request) {
	if !fromPage(w, r) {
		return
	}
	var body struct {
		Ticket string `json:"ticket"`
	}
	if !decode(w, r, &body) {
		return
	}
	if s.Accounts == nil || s.Resolve == nil {
		writeError(w, http.StatusNotFound, "this server is not linked to Bask accounts")
		return
	}
	assertion, err := s.Accounts.FinishSignIn(r.Context(), body.Ticket)
	switch {
	case errors.Is(err, cloud.ErrSignInPending):
		writeJSON(w, http.StatusAccepted, map[string]bool{"waiting": true})
		return
	case errors.Is(err, cloud.ErrSignInOver), errors.Is(err, cloud.ErrNotLinked):
		writeError(w, http.StatusGone, "that code was not approved by an account this server is shared with, or it has expired")
		return
	case err != nil:
		s.logger().Warn("could not finish a Bask account sign-in", "error", err)
		writeError(w, http.StatusBadGateway, "the Bask account service did not answer; try again in a minute")
		return
	}
	cred, err := s.Resolve(r.Context(), assertion)
	switch {
	case errors.Is(err, cloud.ErrAwaitingApproval):
		writeError(w, http.StatusForbidden, "your account is waiting for this server's administrator to allow it")
		return
	case errors.Is(err, cloudauth.ErrNotVerified), errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusForbidden, "this server did not accept that account")
		return
	case err != nil:
		s.fail(w, "resolve a Bask account", err)
		return
	}
	if s.openSession(w, r, cred) {
		writeJSON(w, http.StatusOK, map[string]any{"username": cred.User.Username, "admin": cred.User.Admin})
	}
}

// openSession signs this browser in as cred, or answers with the failure.
func (s *Server) openSession(w http.ResponseWriter, r *http.Request, cred *domain.Credential) bool {
	// The session remembers which token opened it, so it sees exactly what
	// that token may see rather than the whole library.
	secret, err := s.Store.CreateSession(r.Context(), cred.User.ID, cred.TokenID, s.sessionTTL())
	if err != nil {
		s.fail(w, "create session", err)
		return false
	}
	httpsession.Set(w, r, secret, s.sessionTTL())
	return true
}

// fromPage refuses a request another site's page made a browser send.
func fromPage(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get(csrfHeader) == "" {
		writeError(w, http.StatusForbidden, "this request has to come from the page")
		return false
	}
	return true
}

/* ---------- the app opening this site ---------- */

// passLifetime is how long the app has to open the browser.
const passLifetime = time.Minute

// passes are links that sign a browser in once. In memory, because one that
// did not survive a restart is replaced by pressing the button again.
type passes struct {
	mu   sync.Mutex
	held map[string]pass
}

type pass struct {
	token   string
	expires time.Time
}

func (p *passes) issue(token string, now time.Time) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	id := base64.RawURLEncoding.EncodeToString(raw)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.held == nil {
		p.held = map[string]pass{}
	}
	for old, one := range p.held {
		if now.After(one.expires) {
			delete(p.held, old)
		}
	}
	p.held[id] = pass{token: token, expires: now.Add(passLifetime)}
	return id, nil
}

// spend answers with the token behind a pass, once.
func (p *passes) spend(id string, now time.Time) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	one, ok := p.held[id]
	delete(p.held, id)
	if !ok || now.After(one.expires) {
		return ""
	}
	return one.token
}

// issuePass gives an app a link that opens this site signed in as whoever the
// app is signed in as. A link and not the token, which would stay in the
// browser's history.
func (s *Server) issuePass(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.Header.Get("X-Plex-Token"))
	if _, err := s.Store.Credential(r.Context(), token); errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusUnauthorized, "that token is not valid")
		return
	} else if err != nil {
		s.fail(w, "resolve token", err)
		return
	}
	id, err := s.passes.issue(token, time.Now())
	if err != nil {
		s.fail(w, "issue a pass", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": "/web/open/" + id})
}

var viewName = regexp.MustCompile(`^[a-z]+(/[a-z]+)*$`)

// openWithPass spends a pass and shows the page asked for. One that is spent
// or expired still gets there, and finds the sign-in form.
func (s *Server) openWithPass(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if token := s.passes.spend(r.PathValue("pass"), time.Now()); token != "" {
		cred, err := s.Store.Credential(r.Context(), token)
		if err == nil && !s.openSession(w, r, cred) {
			return
		}
	}
	to := "/web/"
	if view := r.URL.Query().Get("view"); viewName.MatchString(view) {
		to += "#/" + view
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}
