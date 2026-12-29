package cloud

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// Signing in to this server's own website with a Bask account.
//
// The page shows a code and opens the account service, where somebody already
// signed in approves it. What comes back is an assertion, the same proof a
// player presents, and good on this server only: nothing here ever holds a
// credential that could act as that person somewhere else.

// ErrAwaitingApproval is a verified identity with no permission here yet.
// Separate from every other refusal because it is the one the viewer can do
// nothing about and the administrator can fix in a click.
var ErrAwaitingApproval = errors.New("this account is waiting for the server's administrator")

// ErrSignInPending is a code nobody has approved yet, and ErrSignInOver one
// that has expired, was used, or was approved by somebody this server is not
// shared with.
var (
	ErrSignInPending = errors.New("nobody has approved that code yet")
	ErrSignInOver    = errors.New("that code cannot be used any more")
)

// SignIn is a code waiting to be approved.
type SignIn struct {
	// Code is shown, and Ticket is what collects the answer. Only the browser
	// that asked holds the ticket.
	Code   string
	Ticket string

	// Page is where to approve it.
	Page      string
	Interval  time.Duration
	ExpiresIn time.Duration
}

func (s *Service) linked(ctx context.Context) (*Link, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	link, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	if link == nil {
		return nil, ErrNotLinked
	}
	return link, nil
}

// StartSignIn asks the service for a code.
func (s *Service) StartSignIn(ctx context.Context) (*SignIn, error) {
	link, err := s.linked(ctx)
	if err != nil {
		return nil, err
	}
	var out struct {
		UserCode   string `json:"user_code"`
		DeviceCode string `json:"device_code"`
		Interval   int    `json:"interval"`
		ExpiresIn  int    `json:"expires_in"`
	}
	endpoint := link.Issuer + "/servers/" + url.PathEscape(link.ServerID) + "/sign-in/start"
	if err := s.call(ctx, http.MethodPost, endpoint, link.Secret, map[string]any{}, &out); err != nil {
		return nil, err
	}
	if out.UserCode == "" || out.DeviceCode == "" {
		return nil, errors.New("the account service sent no code")
	}
	return &SignIn{
		Code: out.UserCode, Ticket: out.DeviceCode,
		Page:      link.Issuer + "/link?code=" + url.QueryEscape(out.UserCode),
		Interval:  time.Duration(max(out.Interval, 1)) * time.Second,
		ExpiresIn: time.Duration(out.ExpiresIn) * time.Second,
	}, nil
}

// FinishSignIn collects the assertion once somebody has approved the code.
func (s *Service) FinishSignIn(ctx context.Context, ticket string) (string, error) {
	link, err := s.linked(ctx)
	if err != nil {
		return "", err
	}
	var out struct {
		Assertion string `json:"assertion"`
	}
	endpoint := link.Issuer + "/servers/" + url.PathEscape(link.ServerID) + "/sign-in/poll"
	err = s.call(ctx, http.MethodPost, endpoint, link.Secret, map[string]any{"device_code": ticket}, &out)
	var refused *refusedError
	if errors.As(err, &refused) {
		switch refused.status {
		case http.StatusPreconditionRequired:
			return "", ErrSignInPending
		case http.StatusBadRequest, http.StatusNotFound, http.StatusGone:
			return "", ErrSignInOver
		}
	}
	if err != nil {
		return "", fmt.Errorf("collect a sign-in: %w", err)
	}
	if out.Assertion == "" {
		return "", errors.New("the account service sent no assertion")
	}
	return out.Assertion, nil
}

// refusedError is the service answering, and saying no.
type refusedError struct {
	status int
	said   string
}

func (e *refusedError) Error() string { return "the account service refused: " + e.said }
