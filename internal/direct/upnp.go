package direct

import (
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Asking the household's router to let one port through, the way a games
// console does. Written out rather than taken from a library because it is one
// question by multicast and three by HTTP.

const (
	ssdpAddress = "239.255.255.250:1900"
	// searchFor is how long routers get to answer.
	searchFor = 3 * time.Second
	maxXML    = 1 << 20

	// leaseFor is how long a router keeps the door open without being asked
	// again, so one that was forgotten about closes by itself.
	leaseFor = time.Hour
)

// The answers to AddPortMapping that mean something.
const (
	errConflict      = 718
	errPermanentOnly = 725
)

var errNoRouter = errors.New("no router answered: it may have UPnP turned off")

// soapError is a refusal by the router itself.
type soapError struct {
	Code        int    `xml:"errorCode"`
	Description string `xml:"errorDescription"`
}

func (e *soapError) Error() string {
	return fmt.Sprintf("the router refused: %s (%d)", strings.TrimSpace(e.Description), e.Code)
}

// router is a gateway that can be asked to open a port.
type router struct {
	control string
	service string
	// local is this machine's address as that router knows it.
	local netip.Addr
	http  *http.Client
}

// findRouter asks every network this machine is on.
func findRouter(ctx context.Context) (*router, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*searchFor)
	defer cancel()

	var (
		mu    sync.Mutex
		found = map[string]netip.Addr{}
		wait  sync.WaitGroup
	)
	for _, local := range privateAddresses() {
		wait.Go(func() {
			for _, location := range search(ctx, local) {
				mu.Lock()
				found[location] = local
				mu.Unlock()
			}
		})
	}
	wait.Wait()

	var last error
	for location, local := range found {
		r, err := describe(ctx, location, local)
		if err == nil {
			return r, nil
		}
		last = err
	}
	if last != nil {
		return nil, last
	}
	return nil, errNoRouter
}

func privateAddresses() []netip.Addr {
	interfaces, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var out []netip.Addr
	for _, one := range interfaces {
		prefix, err := netip.ParsePrefix(one.String())
		if err == nil && prefix.Addr().Is4() && prefix.Addr().IsPrivate() {
			out = append(out, prefix.Addr())
		}
	}
	return out
}

// search returns where routers on one network say they are described.
func search(ctx context.Context, local netip.Addr) []string {
	conn, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(local, 0)))
	if err != nil {
		return nil
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	to, err := net.ResolveUDPAddr("udp4", ssdpAddress)
	if err != nil {
		return nil
	}
	for _, version := range []string{"1", "2"} {
		question := "M-SEARCH * HTTP/1.1\r\nHOST: " + ssdpAddress + "\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\n" +
			"ST: urn:schemas-upnp-org:device:InternetGatewayDevice:" + version + "\r\n\r\n"
		if _, err := conn.WriteToUDP([]byte(question), to); err != nil {
			return nil
		}
	}
	_ = conn.SetReadDeadline(time.Now().Add(searchFor))
	var out []string
	packet := make([]byte, 4096)
	for {
		size, from, err := conn.ReadFromUDPAddrPort(packet)
		if err != nil {
			return out
		}
		if location := locationIn(packet[:size], from.Addr().Unmap()); location != "" {
			out = append(out, location)
		}
	}
}

// locationIn reads an answer, and is empty unless it points at the machine
// that sent it: anything on the network can answer, and none of it gets to
// have this server fetch an address of its choosing.
func locationIn(packet []byte, from netip.Addr) string {
	res, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(packet)), nil)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	location := res.Header.Get("Location")
	parsed, err := url.Parse(location)
	if err != nil || parsed.Scheme != "http" {
		return ""
	}
	if host, err := netip.ParseAddr(parsed.Hostname()); err != nil || host != from {
		return ""
	}
	return location
}

type device struct {
	Services []struct {
		Type    string `xml:"serviceType"`
		Control string `xml:"controlURL"`
	} `xml:"serviceList>service"`
	Devices []device `xml:"deviceList>device"`
}

func (d device) connection() (service, control string) {
	for _, one := range d.Services {
		if strings.Contains(one.Type, ":WANIPConnection:") || strings.Contains(one.Type, ":WANPPPConnection:") {
			return one.Type, one.Control
		}
	}
	for _, inner := range d.Devices {
		if service, control = inner.connection(); control != "" {
			return service, control
		}
	}
	return "", ""
}

func describe(ctx context.Context, location string, local netip.Addr) (*router, error) {
	client := &http.Client{
		Timeout: 5 * time.Second,
		// Straight there and nowhere else.
		Transport:     &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return nil, fmt.Errorf("ask the router about itself: %w", err)
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ask the router about itself: %w", err)
	}
	defer res.Body.Close()
	var root struct {
		Device device `xml:"device"`
	}
	if err := xml.NewDecoder(io.LimitReader(res.Body, maxXML)).Decode(&root); err != nil {
		return nil, fmt.Errorf("read what the router says about itself: %w", err)
	}
	service, control := root.Device.connection()
	if control == "" {
		return nil, errors.New("the router cannot open ports")
	}
	base, err := url.Parse(location)
	if err != nil {
		return nil, err
	}
	target, err := base.Parse(control)
	if err != nil || target.Host != base.Host {
		return nil, errors.New("the router gave an address that is not its own")
	}
	return &router{control: target.String(), service: service, local: local, http: client}, nil
}

// call asks the router to do one thing.
func (r *router) call(ctx context.Context, action string, args [][2]string, out any) error {
	var body strings.Builder
	body.WriteString(`<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" ` +
		`s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:` + action + ` xmlns:u="` + r.service + `">`)
	for _, arg := range args {
		body.WriteString("<" + arg[0] + ">")
		_ = xml.EscapeText(&body, []byte(arg[1]))
		body.WriteString("</" + arg[0] + ">")
	}
	body.WriteString(`</u:` + action + `></s:Body></s:Envelope>`)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.control, strings.NewReader(body.String()))
	if err != nil {
		return fmt.Errorf("ask the router: %w", err)
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPAction", `"`+r.service+"#"+action+`"`)
	res, err := r.http.Do(req)
	if err != nil {
		return fmt.Errorf("ask the router: %w", err)
	}
	defer res.Body.Close()
	var answer struct {
		Body struct {
			Fault *struct {
				Error soapError `xml:"detail>UPnPError"`
			} `xml:"Fault"`
			Inner []byte `xml:",innerxml"`
		} `xml:"Body"`
	}
	if err := xml.NewDecoder(io.LimitReader(res.Body, maxXML)).Decode(&answer); err != nil {
		return fmt.Errorf("read the router's answer (%d): %w", res.StatusCode, err)
	}
	if answer.Body.Fault != nil {
		return &answer.Body.Fault.Error
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the router answered %d", res.StatusCode)
	}
	if out == nil {
		return nil
	}
	return xml.Unmarshal(answer.Body.Inner, out)
}

// externalAddress is the address the router has on the internet side.
func (r *router) externalAddress(ctx context.Context) (netip.Addr, error) {
	var out struct {
		Address string `xml:"NewExternalIPAddress"`
	}
	if err := r.call(ctx, "GetExternalIPAddress", nil, &out); err != nil {
		return netip.Addr{}, err
	}
	address, err := netip.ParseAddr(strings.TrimSpace(out.Address))
	if err != nil {
		return netip.Addr{}, errors.New("the router does not know its own address")
	}
	return address, nil
}

// open lets one port through to this machine, or keeps it open.
func (r *router) open(ctx context.Context, outside, inside int) error {
	lease := int(leaseFor.Seconds())
	for {
		err := r.call(ctx, "AddPortMapping", [][2]string{
			{"NewRemoteHost", ""}, {"NewExternalPort", strconv.Itoa(outside)}, {"NewProtocol", "TCP"},
			{"NewInternalPort", strconv.Itoa(inside)}, {"NewInternalClient", r.local.String()},
			{"NewEnabled", "1"}, {"NewPortMappingDescription", "Bask Media Server"},
			{"NewLeaseDuration", strconv.Itoa(lease)},
		}, nil)
		var refused *soapError
		if errors.As(err, &refused) && refused.Code == errPermanentOnly && lease > 0 {
			lease = 0
			continue
		}
		return err
	}
}

func (r *router) close(ctx context.Context, outside int) error {
	return r.call(ctx, "DeletePortMapping", [][2]string{
		{"NewRemoteHost", ""}, {"NewExternalPort", strconv.Itoa(outside)}, {"NewProtocol", "TCP"},
	}, nil)
}

// shared is an address that only means something inside a provider's own
// network, so nobody outside can reach it whatever the router opens.
func shared(address netip.Addr) bool {
	return address.IsPrivate() || !address.IsGlobalUnicast() || netip.MustParsePrefix("100.64.0.0/10").Contains(address)
}
