package direct

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"go.uber.org/goleak"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

type values map[string]string

func (v values) ServerValue(_ context.Context, key string) (string, error) { return v[key], nil }
func (v values) SetServerValue(_ context.Context, key, value string) error {
	v[key] = value
	return nil
}

const testHost = "abc.direct.example"

type names struct {
	from      netip.Addr
	reachable bool
	published string
	forgotten bool
	failing   error
}

func (n *names) DirectName(context.Context) (string, netip.Addr, error) {
	return testHost, n.from, n.failing
}
func (n *names) DirectProof(context.Context, []string) error { return nil }
func (n *names) DirectCheck(context.Context, int) (bool, error) {
	return n.reachable, nil
}
func (n *names) DirectForget(context.Context) error { n.forgotten = true; return nil }
func (n *names) PublishDirect(_ context.Context, address string) error {
	n.published = address
	return nil
}

type gate struct {
	outside netip.Addr
	opened  int
	closed  int
	err     error
}

func (g *gate) externalAddress(context.Context) (netip.Addr, error) { return g.outside, nil }
func (g *gate) open(_ context.Context, outside, _ int) error {
	if g.err == nil {
		g.opened = outside
	}
	return g.err
}
func (g *gate) close(_ context.Context, outside int) error { g.closed = outside; return nil }

func selfSigned(t *testing.T, host string, life time.Duration) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{host}, IsCA: true, BasicConstraintsValid: true,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(life),
	}, &x509.Certificate{SerialNumber: big.NewInt(1)}, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := encodeKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), encoded
}

func aService(t *testing.T) (*Service, *names, *gate, *int) {
	t.Helper()
	house := netip.MustParseAddr("203.0.113.7")
	n, g, issued := &names{from: house, reachable: true}, &gate{outside: house}, 0
	s := &Service{
		Values: values{EnabledKey: "on"}, Names: n,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "hello") }),
	}
	s.router = func(context.Context) (gateway, error) { return g, nil }
	s.issue = func(context.Context, *ecdsa.PrivateKey, string, func(context.Context, []string) error) ([]byte, []byte, error) {
		issued++
		cert, key := selfSigned(t, testHost, 90*24*time.Hour)
		return cert, key, nil
	}
	s.init()
	t.Cleanup(s.stopServing)
	return s, n, g, &issued
}

func status(t *testing.T, s *Service) Status {
	t.Helper()
	out, err := s.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTurningItOnOpensADoorAndTurningItOffClosesIt(t *testing.T) {
	ctx := context.Background()
	s, n, g, issued := aService(t)
	s.round(ctx)

	got := status(t, s)
	if !got.Reachable || got.Address != fmt.Sprintf("https://%s:%d", testHost, g.opened) || n.published != got.Address {
		t.Fatalf("status %+v, published %q, opened %d", got, n.published, g.opened)
	}

	st, err := s.load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM([]byte(st.Cert))
	client := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true, TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: testHost},
	}}
	res, err := client.Get(fmt.Sprintf("https://127.0.0.1:%d/", s.inside))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	s.round(ctx)
	if *issued != 1 {
		t.Errorf("asked for %d certificates", *issued)
	}

	if err := s.Set(ctx, false); err != nil {
		t.Fatal(err)
	}
	s.round(ctx)
	if g.closed != g.opened || n.published != "" || !n.forgotten || s.server != nil {
		t.Errorf("closed %d of %d, published %q, forgotten %v", g.closed, g.opened, n.published, n.forgotten)
	}
	n.forgotten = false
	s.round(ctx)
	if n.forgotten {
		t.Error("undone twice")
	}
}

func TestAnAddressNobodyCanReachIsNotHandedOut(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		change func(*names, *gate)
		says   string
	}{
		"nothing got through": {func(n *names, _ *gate) { n.reachable = false }, "firewall"},
		"no router": {func(n *names, g *gate) {
			n.reachable, g.err = false, errNoRouter
		}, "by hand"},
		"an address shared by the provider": {func(n *names, g *gate) {
			n.reachable, g.outside = false, netip.MustParseAddr("100.70.1.2")
		}, "several households"},
		"a modem that is a router too": {func(n *names, g *gate) {
			n.reachable, g.outside = false, netip.MustParseAddr("192.168.0.20")
		}, "DMZ to 192.168.0.20"},
	} {
		t.Run(name, func(t *testing.T) {
			s, n, g, _ := aService(t)
			n.published = "https://old"
			tc.change(n, g)
			s.round(ctx)
			got := status(t, s)
			if got.Reachable || n.published != "" || !strings.Contains(got.Note, tc.says) {
				t.Errorf("status %+v, published %q", got, n.published)
			}
		})
	}
}

func TestAPortForwardedByHandIsEnough(t *testing.T) {
	s, n, g, _ := aService(t)
	g.err = errNoRouter
	s.round(context.Background())
	if got := status(t, s); !got.Reachable || n.published == "" {
		t.Errorf("status %+v", got)
	}
}

func TestAModemThatPassesEverythingOnIsFine(t *testing.T) {
	s, _, g, _ := aService(t)
	g.outside = netip.MustParseAddr("192.168.0.20")
	s.round(context.Background())
	if got := status(t, s); !got.Reachable || g.opened == 0 {
		t.Errorf("status %+v, opened %d", got, g.opened)
	}
}

func TestATakenPortIsSwappedForAnother(t *testing.T) {
	ctx := context.Background()
	s, _, g, _ := aService(t)
	g.err = &soapError{Code: errConflict}
	s.round(ctx)
	st, err := s.load(ctx)
	if err != nil || st.Port != 0 {
		t.Fatalf("still on port %d, %v", st.Port, err)
	}
	g.err = nil
	s.round(ctx)
	if !status(t, s).Reachable {
		t.Errorf("status %+v", status(t, s))
	}
}

func TestACertificateIsRenewedEarlyAndKeptWhenThatFails(t *testing.T) {
	ctx := context.Background()
	s, _, _, issued := aService(t)
	cert, key := selfSigned(t, testHost, 10*24*time.Hour)
	if err := s.save(ctx, state{Port: 0, Host: testHost, Cert: string(cert), Key: string(key)}); err != nil {
		t.Fatal(err)
	}
	works := s.issue
	tries := 0
	s.issue = func(context.Context, *ecdsa.PrivateKey, string, func(context.Context, []string) error) ([]byte, []byte, error) {
		tries++
		return nil, nil, errors.New("busy")
	}
	s.round(ctx)
	s.round(ctx)
	if !status(t, s).Reachable || tries != 1 {
		t.Errorf("status %+v after %d tries", status(t, s), tries)
	}
	s.issue, s.holdOff = works, time.Time{}
	s.round(ctx)
	if *issued != 1 {
		t.Errorf("renewed %d times", *issued)
	}
}

func TestOnlyARouterMaySayWhereItIs(t *testing.T) {
	answer := func(location string) []byte {
		return []byte("HTTP/1.1 200 OK\r\nLOCATION: " + location + "\r\nST: x\r\n\r\n")
	}
	router := netip.MustParseAddr("192.168.1.1")
	if got := locationIn(answer("http://192.168.1.1:5000/desc.xml"), router); got == "" {
		t.Error("a router was not believed")
	}
	for _, location := range []string{"http://192.168.1.9/", "http://example.com/", "https://192.168.1.1/", "file:///etc", ""} {
		if got := locationIn(answer(location), router); got != "" {
			t.Errorf("believed %q", got)
		}
	}
}

func TestAskingARouter(t *testing.T) {
	ctx := context.Background()
	var asked []string
	permanentOnly := true
	mux := http.NewServeMux()
	mux.HandleFunc("GET /desc.xml", func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `<root xmlns="urn:schemas-upnp-org:device-1-0"><device><deviceList><device><deviceList><device><serviceList>
			<service><serviceType>urn:schemas-upnp-org:service:WANIPConnection:1</serviceType><controlURL>/ctl</controlURL></service>
			</serviceList></device></deviceList></device></deviceList></device></root>`)
	})
	mux.HandleFunc("POST /ctl", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_, action, _ := strings.Cut(strings.Trim(r.Header.Get("SOAPAction"), `"`), "#")
		asked = append(asked, action)
		envelope := func(inner string) {
			io.WriteString(w, `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body>`+inner+`</s:Body></s:Envelope>`)
		}
		switch {
		case action == "GetExternalIPAddress":
			envelope(`<u:GetExternalIPAddressResponse xmlns:u="x"><NewExternalIPAddress>203.0.113.7</NewExternalIPAddress></u:GetExternalIPAddressResponse>`)
		case action == "AddPortMapping" && permanentOnly && !strings.Contains(string(body), "<NewLeaseDuration>0<"):
			w.WriteHeader(http.StatusInternalServerError)
			envelope(`<s:Fault><faultcode>s:Client</faultcode><detail><UPnPError xmlns="urn:schemas-upnp-org:control-1-0"><errorCode>725</errorCode><errorDescription>OnlyPermanentLeasesSupported</errorDescription></UPnPError></detail></s:Fault>`)
		default:
			envelope(`<u:` + action + `Response xmlns:u="x"/>`)
		}
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	r, err := describe(ctx, server.URL+"/desc.xml", netip.MustParseAddr("192.168.1.5"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.externalAddress(ctx); err != nil || got.String() != "203.0.113.7" {
		t.Errorf("external address %v, %v", got, err)
	}
	if err := r.open(ctx, 23456, 23456); err != nil {
		t.Error(err)
	}
	if err := r.close(ctx, 23456); err != nil {
		t.Error(err)
	}
	if got := strings.Join(asked, " "); got != "GetExternalIPAddress AddPortMapping AddPortMapping DeletePortMapping" {
		t.Errorf("asked %s", got)
	}
}

func TestSharedAddresses(t *testing.T) {
	for address, want := range map[string]bool{
		"203.0.113.7": false, "100.64.0.1": true, "100.127.255.1": true, "100.128.0.1": false,
		"10.1.2.3": true, "192.168.1.1": true, "0.0.0.0": true,
	} {
		if got := shared(netip.MustParseAddr(address)); got != want {
			t.Errorf("shared(%s) = %v", address, got)
		}
	}
}

// Whatever else is on this network, looking must not hang or leak.
func TestLookingForARouterEnds(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _ = findRouter(ctx)
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("took %s", took)
	}
}
