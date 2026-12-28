package cloud

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"time"
)

// The account service's half of a direct connection: a name in the DNS, the
// proof a certificate authority asks for, and somebody outside to try the
// door. See the direct package for the rest.

// DirectName points this server's name at the address this call comes from,
// which is the household's own. It cannot be pointed anywhere else.
func (s *Service) DirectName(ctx context.Context) (host string, from netip.Addr, err error) {
	var out struct {
		Host    string `json:"host"`
		Address string `json:"address"`
	}
	// Over IPv4 whatever else there is, because it is an IPv4 port a router
	// lets through.
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp4", address)
		},
	}
	defer transport.CloseIdleConnections()
	if err := s.direct(ctx, &http.Client{Timeout: 15 * time.Second, Transport: transport}, http.MethodPut, "", struct{}{}, &out); err != nil {
		return "", netip.Addr{}, err
	}
	if out.Host == "" {
		return "", netip.Addr{}, errors.New("the account service gave this server no name")
	}
	from, err = netip.ParseAddr(out.Address)
	return out.Host, from, err
}

// DirectProof publishes the records a certificate authority looks for.
func (s *Service) DirectProof(ctx context.Context, records []string) error {
	return s.direct(ctx, s.client(), http.MethodPut, "/proof", map[string]any{"records": records}, nil)
}

// DirectCheck asks the service to try this server's door.
func (s *Service) DirectCheck(ctx context.Context, port int) (bool, error) {
	var out struct {
		Reachable bool `json:"reachable"`
	}
	err := s.direct(ctx, &http.Client{Timeout: 30 * time.Second}, http.MethodPost, "/check", map[string]any{"port": port}, &out)
	return out.Reachable, err
}

// DirectForget takes the name out of the DNS.
func (s *Service) DirectForget(ctx context.Context) error {
	err := s.direct(ctx, s.client(), http.MethodDelete, "", nil, nil)
	if errors.Is(err, ErrNotLinked) {
		// Unlinked since. There is no name to take away any more.
		return nil
	}
	return err
}

// PublishDirect puts the address in front of the ones somebody typed, and
// takes it out again when it is empty.
func (s *Service) PublishDirect(ctx context.Context, address string) error {
	was, err := s.Values.ServerValue(ctx, directKey)
	if err != nil || was == address {
		return err
	}
	link, err := s.Link(ctx)
	if err != nil {
		return err
	}
	if link != nil {
		typed, err := s.Addresses(ctx)
		if err != nil {
			return err
		}
		if err := s.publish(ctx, link, address, typed); err != nil {
			return err
		}
	} else if address != "" {
		return ErrNotLinked
	}
	return s.Values.SetServerValue(ctx, directKey, address)
}

func (s *Service) direct(ctx context.Context, client *http.Client, method, path string, body, out any) error {
	link, err := s.Link(ctx)
	if err != nil {
		return err
	}
	if link == nil {
		return ErrNotLinked
	}
	return s.callWith(ctx, client, method, link.Issuer+"/servers/"+url.PathEscape(link.ServerID)+"/direct"+path, link.Secret, body, out)
}
