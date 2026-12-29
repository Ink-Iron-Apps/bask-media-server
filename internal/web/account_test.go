package web_test

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
	"time"

	"github.com/inknironapps/bask-media-server/internal/cloud"
	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/web"
)

// fakeAccounts is an account service where the test decides who approves.
type fakeAccounts struct {
	answer string
	err    error
}

func (f *fakeAccounts) Link(context.Context) (*cloud.Link, error) { return &cloud.Link{}, nil }

func (f *fakeAccounts) StartSignIn(context.Context) (*cloud.SignIn, error) {
	return &cloud.SignIn{Code: "ABCD-2346", Ticket: "ticket-1", Page: "https://account.example/link?code=ABCD-2346",
		Interval: 5 * time.Second, ExpiresIn: 10 * time.Minute}, nil
}

func (f *fakeAccounts) FinishSignIn(_ context.Context, ticket string) (string, error) {
	if ticket != "ticket-1" {
		return "", cloud.ErrSignInOver
	}
	return f.answer, f.err
}

func TestABaskAccountSignsInToTheWebsite(t *testing.T) {
	accounts := &fakeAccounts{err: cloud.ErrSignInPending}
	var h *harness
	h = newHarnessWith(t, func(s *web.Server) {
		s.Accounts = accounts
		s.Resolve = func(ctx context.Context, assertion string) (*domain.Credential, error) {
			if assertion != "kitchen" {
				return nil, cloud.ErrAwaitingApproval
			}
			users, err := h.db.Users(ctx)
			if err != nil {
				return nil, err
			}
			return h.db.CredentialForUser(ctx, users[0].ID)
		}
	})
	if _, body := h.call(http.MethodGet, "/web/api/sign-in", nil); body["account"] != true {
		t.Fatalf("options = %v", body)
	}
	_, started := h.call(http.MethodPost, "/web/api/account/start", nil)
	if started["code"] != "ABCD-2346" || started["page"] != "https://account.example/link?code=ABCD-2346" {
		t.Fatalf("start = %v", started)
	}
	finish := func(ticket string) int {
		t.Helper()
		res, _ := h.call(http.MethodPost, "/web/api/account/finish", map[string]any{"ticket": ticket})
		return res.StatusCode
	}
	signedIn := func() bool {
		t.Helper()
		res, _ := h.call(http.MethodGet, "/web/api/session", nil)
		return res.StatusCode == http.StatusOK
	}

	if got := finish("ticket-1"); got != http.StatusAccepted {
		t.Fatalf("before anybody approves = %d", got)
	}
	if got := finish("made-up"); got != http.StatusGone {
		t.Fatalf("a made-up ticket = %d", got)
	}
	accounts.answer, accounts.err = "a stranger", nil
	if got := finish("ticket-1"); got != http.StatusForbidden || signedIn() {
		t.Fatalf("somebody not let in yet = %d", got)
	}
	accounts.answer = "kitchen"
	if got := finish("ticket-1"); got != http.StatusOK || !signedIn() {
		t.Fatalf("approved = %d, signed in %v", got, signedIn())
	}
}

func TestAnUnlinkedServerOffersOnlyATokenToSignInWith(t *testing.T) {
	h := newHarness(t)
	if _, body := h.call(http.MethodGet, "/web/api/sign-in", nil); body["account"] != false {
		t.Fatalf("options = %v", body)
	}
	if res, _ := h.call(http.MethodPost, "/web/api/account/start", nil); res.StatusCode != http.StatusNotFound {
		t.Fatalf("start = %d", res.StatusCode)
	}
}

func TestTheAppOpensTheSiteSignedInOnce(t *testing.T) {
	h := newHarness(t)
	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	pass := func(token string) (int, string) {
		t.Helper()
		r, _ := http.NewRequest(http.MethodPost, h.server.URL+"/web/api/pass", nil)
		r.Header.Set("X-Plex-Token", token)
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		_, path, _ := strings.Cut(string(body), `"path":"`)
		path, _, _ = strings.Cut(path, `"`)
		return res.StatusCode, path
	}
	open := func(path string) *http.Response {
		t.Helper()
		res, err := browser.Get(h.server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res
	}

	if code, _ := pass("not-a-token"); code != http.StatusUnauthorized {
		t.Fatalf("a bad token = %d", code)
	}
	_, path := pass(h.token)
	res := open(path + "?view=manage/overview")
	if to := res.Header.Get("Location"); to != "/web/#/manage/overview" || len(res.Cookies()) == 0 {
		t.Fatalf("opened at %q with %d cookies", to, len(res.Cookies()))
	}
	if res := open("/web/api/session"); res.StatusCode != http.StatusOK {
		t.Fatalf("signed in = %d", res.StatusCode)
	}
	if again := open(path + "?view=//evil.example"); len(again.Cookies()) != 0 || again.Header.Get("Location") != "/web/" {
		t.Fatalf("a spent pass set %d cookies and went to %q", len(again.Cookies()), again.Header.Get("Location"))
	}
}
