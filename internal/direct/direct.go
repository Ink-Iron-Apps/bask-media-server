// Package direct makes this server reachable from outside the household
// without anybody setting anything up: it asks the router for a port, gets a
// name from the Bask account service and a certificate for that name, and
// answers there.
//
// What is sent then goes straight between the two houses. Nothing of Bask's is
// in the middle, so nobody's connection is the limit but their own.
//
// It is off until somebody turns it on, because it puts a door on the
// internet. What is behind the door has no administration in it.
package direct

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// EnabledKey is anything at all when somebody has turned this on.
	EnabledKey = "direct.enabled"
	// stateKey is the port, the name and the certificate, kept so a restart
	// neither moves the server nor asks for another certificate.
	stateKey = "direct.state"

	// every is how often the door is checked: well inside the lease, and soon
	// enough after a household's address changes.
	every = 10 * time.Minute
	// afterFailure is how long the certificate authority is left alone when
	// it said no. It counts failures and stops answering anybody with many.
	afterFailure = time.Hour
	oneRound     = 3 * time.Minute
)

// Names is the half the account service does.
type Names interface {
	// DirectName points this server's own name at wherever this call comes
	// from, and says what the name and that address are.
	DirectName(ctx context.Context) (host string, from netip.Addr, err error)
	// DirectProof publishes the records a certificate authority looks for.
	DirectProof(ctx context.Context, records []string) error
	// DirectCheck asks whether this server answers from outside.
	DirectCheck(ctx context.Context, port int) (bool, error)
	// DirectForget takes the name away.
	DirectForget(ctx context.Context) error
	// PublishDirect puts an address in front of the ones somebody typed.
	// Empty takes it out.
	PublishDirect(ctx context.Context, address string) error
}

// Values is where this keeps its settings.
type Values interface {
	ServerValue(ctx context.Context, key string) (string, error)
	SetServerValue(ctx context.Context, key, value string) error
}

type gateway interface {
	externalAddress(ctx context.Context) (netip.Addr, error)
	open(ctx context.Context, outside, inside int) error
	close(ctx context.Context, outside int) error
}

// Status is what the settings page shows.
type Status struct {
	Enabled bool `json:"enabled"`
	// Reachable is that somebody outside asked and was answered.
	Reachable bool   `json:"reachable"`
	Address   string `json:"address,omitempty"`
	// Note is what is happening, or what is in the way.
	Note string `json:"note,omitempty"`
}

type state struct {
	Port       int    `json:"port"`
	Host       string `json:"host"`
	AccountKey string `json:"accountKey"`
	Cert       string `json:"cert"`
	Key        string `json:"key"`
}

// Service keeps the door.
type Service struct {
	Values  Values
	Names   Names
	Handler http.Handler
	Log     *slog.Logger

	// For tests, which have no router and no authority.
	router func(context.Context) (gateway, error)
	issue  func(context.Context, *ecdsa.PrivateKey, string, func(context.Context, []string) error) ([]byte, []byte, error)

	once sync.Once
	wake chan struct{}
	cert atomic.Pointer[tls.Certificate]

	mu     sync.Mutex
	status Status

	// Only the loop touches these.
	server  *http.Server
	served  chan struct{}
	inside  int
	holdOff time.Time
}

func (s *Service) init() {
	s.once.Do(func() {
		s.wake = make(chan struct{}, 1)
		if s.Log == nil {
			s.Log = slog.Default()
		}
		if s.router == nil {
			s.router = func(ctx context.Context) (gateway, error) {
				found, err := findRouter(ctx)
				if err != nil {
					return nil, err
				}
				return found, nil
			}
		}
		if s.issue == nil {
			s.issue = func(ctx context.Context, account *ecdsa.PrivateKey, host string, prove func(context.Context, []string) error) ([]byte, []byte, error) {
				return obtain(ctx, account, host, prove)
			}
		}
	})
}

// Status is how things stand.
func (s *Service) Status(ctx context.Context) (Status, error) {
	enabled, err := s.Values.ServerValue(ctx, EnabledKey)
	if err != nil {
		return Status{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.status
	out.Enabled = enabled != ""
	if out.Enabled && out.Note == "" {
		out.Note = "Setting it up. This takes a minute or two."
	}
	return out, nil
}

// Set turns this on or off, and starts doing something about it at once.
func (s *Service) Set(ctx context.Context, on bool) error {
	s.init()
	value := ""
	if on {
		value = "on"
	}
	if err := s.Values.SetServerValue(ctx, EnabledKey, value); err != nil {
		return err
	}
	s.report(Status{})
	s.wakeSoon()
	return nil
}

func (s *Service) wakeSoon() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Service) report(status Status) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status = status
}

// Run keeps the door as it was asked to be until the context ends.
func (s *Service) Run(ctx context.Context) {
	s.init()
	defer func() {
		// The router's lease is left to run out: this is as likely to be an
		// update as the end, and the new version wants the same port.
		s.stopServing()
	}()
	timer := time.NewTicker(every)
	defer timer.Stop()
	for {
		s.round(ctx)
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-s.wake:
			// Somebody asked, so an earlier refusal is not in the way.
			s.holdOff = time.Time{}
		}
	}
}

func (s *Service) round(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, oneRound)
	defer cancel()
	enabled, err := s.Values.ServerValue(ctx, EnabledKey)
	if err != nil {
		s.Log.Warn("could not read the direct connection setting", "error", err)
		return
	}
	if enabled == "" {
		if err := s.takeDown(ctx); err != nil {
			s.Log.Warn("could not close the direct connection", "error", err)
		}
		return
	}
	status, err := s.putUp(ctx)
	if err != nil {
		if ctx.Err() != nil && errors.Is(context.Cause(ctx), context.Canceled) {
			return
		}
		status.Note = err.Error()
		s.Log.Warn("no direct connection", "error", err)
	}
	s.report(status)
}

func (s *Service) load(ctx context.Context) (state, error) {
	var st state
	raw, err := s.Values.ServerValue(ctx, stateKey)
	if err != nil || raw == "" {
		return st, err
	}
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		// Unreadable is the same as never having had one.
		return state{}, nil
	}
	return st, nil
}

func (s *Service) save(ctx context.Context, st state) error {
	encoded, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("write the direct connection: %w", err)
	}
	return s.Values.SetServerValue(ctx, stateKey, string(encoded))
}

// putUp does whatever is not done yet, and checks that it worked.
func (s *Service) putUp(ctx context.Context) (Status, error) {
	st, err := s.load(ctx)
	if err != nil {
		return Status{}, err
	}
	if st.Port == 0 {
		if st.Port, err = randomPort(); err != nil {
			return Status{}, err
		}
	}

	host, from, err := s.Names.DirectName(ctx)
	if err != nil {
		return Status{}, err
	}
	if st.Host = host; from.IsValid() && shared(from) {
		return Status{}, errors.New("the account service did not see an address on the internet")
	}
	address := "https://" + net.JoinHostPort(host, strconv.Itoa(st.Port))
	status := Status{Address: address}
	// Before the certificate, so a second go does not begin with another port.
	if err := s.save(ctx, st); err != nil {
		return status, err
	}

	if err := s.certify(ctx, &st); err != nil {
		return status, err
	}
	if err := s.serve(st.Port); err != nil {
		return status, err
	}

	// A router that will not be asked is not the end of it: somebody may have
	// opened the port by hand, which the check finds out.
	blocked := s.openPort(ctx, st.Port, from)
	var refused *soapError
	if errors.As(blocked, &refused) && refused.Code == errConflict {
		// Another machine in the house has that one. Another port, next time.
		s.stopServing()
		st.Port = 0
		if err := s.save(ctx, st); err != nil {
			return status, err
		}
		s.wakeSoon()
		return status, errors.New("that port is taken, trying another")
	}
	reachable, err := s.Names.DirectCheck(ctx, st.Port)
	if err != nil {
		return status, err
	}
	if !reachable {
		if err := s.publish(ctx, ""); err != nil {
			s.Log.Warn("could not take back the direct address", "error", err)
		}
		var further *inFront
		if errors.As(blocked, &further) {
			return status, further
		}
		if blocked != nil {
			return status, fmt.Errorf("%w. To do it by hand, forward TCP port %d on the router to this machine", blocked, st.Port)
		}
		return status, fmt.Errorf("the router opened port %d and nothing got through. A firewall on this machine may be stopping it", st.Port)
	}
	if err := s.publish(ctx, address); err != nil {
		return status, err
	}
	status.Reachable, status.Note = true, "Reachable from anywhere."
	return status, nil
}

func (s *Service) publish(ctx context.Context, address string) error {
	return s.Names.PublishDirect(ctx, address)
}

func (s *Service) openPort(ctx context.Context, port int, from netip.Addr) error {
	gate, err := s.router(ctx)
	if err != nil {
		return err
	}
	// Opened whatever its address turns out to be: the box in front of it may
	// be passing everything on already.
	if err := gate.open(ctx, port, s.inside); err != nil {
		return err
	}
	outside, err := gate.externalAddress(ctx)
	switch {
	case err != nil || outside == from:
		return nil
	case outside.IsPrivate():
		return &inFront{fmt.Sprintf("there is a second router between yours and the internet, most likely the modem. "+
			"In the modem's settings, turn on bridge mode, or set its DMZ to %s, which is your router", outside)}
	default:
		return &inFront{"the internet provider shares one address between several households, so no router setting can let anybody in. " +
			"Tailscale Funnel works here"}
	}
}

// inFront is something past the router that is in the way, which a port
// forwarded on the router would not get around.
type inFront struct{ says string }

func (e *inFront) Error() string { return e.says }

// certify makes sure there is a certificate to answer with.
func (s *Service) certify(ctx context.Context, st *state) error {
	cert, due := usable(st.Cert, st.Key, st.Host, time.Now())
	if cert != nil {
		s.cert.Store(cert)
	}
	if !due {
		return nil
	}
	if time.Now().Before(s.holdOff) {
		if cert != nil {
			return nil
		}
		return errors.New("waiting before asking for a certificate again")
	}

	account, err := decodeKey(st.AccountKey)
	if err != nil {
		if account, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
			return fmt.Errorf("make a key: %w", err)
		}
		encoded, err := encodeKey(account)
		if err != nil {
			return err
		}
		st.AccountKey = string(encoded)
		if err := s.save(ctx, *st); err != nil {
			return err
		}
	}
	certPEM, keyPEM, err := s.issue(ctx, account, st.Host, s.Names.DirectProof)
	if err != nil {
		s.holdOff = time.Now().Add(afterFailure)
		if cert != nil {
			// The one there is has weeks left in it.
			s.Log.Warn("could not renew the certificate", "error", err)
			return nil
		}
		return err
	}
	st.Cert, st.Key = string(certPEM), string(keyPEM)
	if cert, _ = usable(st.Cert, st.Key, st.Host, time.Now()); cert == nil {
		s.holdOff = time.Now().Add(afterFailure)
		return errors.New("the certificate that came back is not one for this server")
	}
	s.cert.Store(cert)
	return s.save(ctx, *st)
}

// serve starts answering, on the port the router was given if it is free here.
func (s *Service) serve(port int) error {
	if s.server != nil {
		select {
		case <-s.served:
			// It stopped by itself. Start again.
			s.server = nil
		default:
			return nil
		}
	}
	listener, err := net.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		return fmt.Errorf("listen for direct connections: %w", err)
	}
	s.inside = listener.Addr().(*net.TCPAddr).Port
	s.server = &http.Server{
		Handler:           s.Handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		// Strangers knock on any open port, and each would be a line.
		ErrorLog: slog.NewLogLogger(s.Log.Handler(), slog.LevelDebug),
		TLSConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
				if cert := s.cert.Load(); cert != nil {
					return cert, nil
				}
				return nil, errors.New("no certificate")
			},
		},
	}
	s.served = make(chan struct{})
	go func(server *http.Server, done chan struct{}) {
		defer close(done)
		if err := server.ServeTLS(listener, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.Log.Error("direct connections stopped", "error", err)
		}
	}(s.server, s.served)
	s.Log.Info("answering direct connections", "port", s.inside)
	return nil
}

func (s *Service) stopServing() {
	if s.server == nil {
		return
	}
	_ = s.server.Close()
	<-s.served
	s.server = nil
}

// takeDown undoes everything, and does nothing where there is nothing.
func (s *Service) takeDown(ctx context.Context) error {
	s.stopServing()
	st, err := s.load(ctx)
	if err != nil || st.Host == "" {
		return err
	}
	if gate, err := s.router(ctx); err == nil {
		if err := gate.close(ctx, st.Port); err != nil {
			s.Log.Debug("the router did not close the port", "error", err)
		}
	}
	if err := errors.Join(s.Names.PublishDirect(ctx, ""), s.Names.DirectForget(ctx)); err != nil {
		// Left as it is, so the next round has another go.
		return err
	}
	// The certificate stays for the next time. The name is what says there is
	// something to undo.
	st.Host = ""
	return s.save(ctx, st)
}

// randomPort keeps clear of the numbers strangers try first, and of the ones
// this machine lends out for a moment at a time.
func randomPort() (int, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(12000))
	if err != nil {
		return 0, fmt.Errorf("choose a port: %w", err)
	}
	return 20000 + int(n.Int64()), nil
}
