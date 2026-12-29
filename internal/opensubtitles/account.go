package opensubtitles

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"
)

// ErrSignIn means the service would not have the name and password. Distinct
// from a refused key, because it is a different box to correct.
var ErrSignIn = errors.New("OpenSubtitles refused the username and password: correct them in the admin interface")

// vipHost is where the service sends some accounts after they sign in. The
// only other host a sign-in may name, so an answer cannot point the key and
// the token at a stranger.
const vipHost = "vip-api.opensubtitles.com"

// tokenLife is how long a sign-in is used before a new one. The service's own
// last a day.
const tokenLife = 12 * time.Hour

// Login is a name and password at the service, which raise the daily
// allowance from an address's to an account's.
type Login struct{ Username, Password string }

// Session remembers a sign-in between clients, because the service rations
// signing in more tightly than anything else. The zero value is ready to use.
type Session struct {
	mu sync.Mutex

	// key and login are what the rest of this belongs to.
	key   string
	login Login

	token   string
	base    string
	at      time.Time
	allowed int
	refused bool
}

// Allowed is how many downloads a day the account said it has, and zero
// before anybody has signed in.
func (s *Session) Allowed() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.allowed
}

// SignIn makes sure there is a sign-in to use, and says ErrSignIn when the
// name or password is wrong. Without a name it does nothing.
func (c *Client) SignIn(ctx context.Context) error {
	if c.Key == "" {
		return ErrNoKey
	}
	if c.Login.Username == "" || c.Session == nil {
		return nil
	}
	s := c.Session
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.key != c.Key || s.login != c.Login {
		s.key, s.login = c.Key, c.Login
		s.token, s.base, s.allowed, s.refused = "", "", 0, false
	}
	if s.refused {
		// Asked once and answered. The service blocks a client that keeps
		// sending a password it has already turned down.
		return ErrSignIn
	}
	if s.token != "" && time.Since(s.at) < tokenLife {
		return nil
	}

	body, err := json.Marshal(map[string]string{"username": c.Login.Username, "password": c.Login.Password})
	if err != nil {
		return err
	}
	var answer struct {
		Token   string `json:"token"`
		BaseURL string `json:"base_url"`
		User    struct {
			AllowedDownloads int `json:"allowed_downloads"`
		} `json:"user"`
	}
	status, err := c.send(ctx, BaseURL, "", http.MethodPost, "/login", body, &answer)
	switch {
	case status == http.StatusUnauthorized:
		s.refused = true
		return ErrSignIn
	case errors.Is(err, ErrQuota):
		// Too many sign-ins, which says nothing about downloads.
		return errors.New("OpenSubtitles is limiting sign-ins: try again in an hour")
	case err != nil:
		return err
	case answer.Token == "":
		return errors.New("OpenSubtitles answered a sign-in without a token")
	}
	s.token, s.base, s.at, s.allowed = answer.Token, BaseURL, time.Now(), answer.User.AllowedDownloads
	if answer.BaseURL == vipHost {
		s.base = "https://" + vipHost + "/api/v1"
	}
	return nil
}

// signedIn is where to send a request and what to send with it: the account's
// when there is one, and the plain service otherwise.
func (c *Client) signedIn() (base, token string) {
	if s := c.Session; s != nil && c.Login.Username != "" {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.token != "" && s.key == c.Key && s.login == c.Login {
			return s.base, s.token
		}
	}
	return BaseURL, ""
}

// forget drops a token the service no longer takes, unless it has been
// replaced meanwhile.
func (s *Session) forget(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token == token {
		s.token = ""
	}
}
