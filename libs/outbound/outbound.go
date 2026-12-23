// Package outbound connects to addresses that members supply: Client for HTTP
// and DialContext for other protocols over TCP. It
// refuses to connect to an internal address: loopback, private, link-local,
// shared (100.64.0.0/10), unique-local, unspecified, multicast or broadcast.
// The check runs on the address actually being connected to, so it applies to
// redirects and to names that resolve to an internal address. Proxy settings
// are ignored, since a proxy would resolve the name out of sight of the check.
//
// An installation with its own internal server lists its host name (or IP
// literal), without a port, in OUTBOUND_ALLOWED_HOSTS, comma-separated. The
// list is empty by default.
package outbound

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"
)

// AllowedHostsEnv names the setting that lists hosts exempt from the check.
const AllowedHostsEnv = "OUTBOUND_ALLOWED_HOSTS"

// ErrRefused reports a refused address. Its text is the whole message a member
// may see: the errors that wrap it can name the address and what it resolved
// to, so test with errors.Is and show ErrRefused itself.
var ErrRefused = errors.New("this address is not allowed: use a public address")

var transport = newTransport()

// Client returns a client that only connects to permitted addresses.
func Client(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: transport}
}

// CheckURL refuses anything but an http or https URL with a host.
func CheckURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return ErrRefused
	}
	return nil
}

func newTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	t.DialContext = DialContext
	return t
}

// DialContext connects to a permitted address. Use it in place of a net.Dialer
// for a host that a member supplies.
func DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if !hostAllowed(host, os.Getenv(AllowedHostsEnv)) {
		d.Control = checkAddress
	}
	return d.DialContext(ctx, network, address)
}

func hostAllowed(host, list string) bool {
	normalise := func(s string) string {
		return strings.TrimSuffix(strings.Trim(strings.ToLower(strings.TrimSpace(s)), "[]"), ".")
	}
	host = normalise(host)
	for _, entry := range strings.Split(list, ",") {
		if e := normalise(entry); e != "" && e == host {
			return true
		}
	}
	return false
}

// checkAddress is the dialer's Control hook: address is the resolved ip:port
// about to be connected to.
func checkAddress(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || internal(ap.Addr()) {
		return fmt.Errorf("%s: %w", address, ErrRefused)
	}
	return nil
}

var (
	refusedPrefixes = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),          // "this network"
		netip.MustParsePrefix("100.64.0.0/10"),      // shared address space
		netip.MustParsePrefix("255.255.255.255/32"), // broadcast
		netip.MustParsePrefix("64:ff9b:1::/48"),     // local-use IPv4 translation
	}
	nat64      = netip.MustParsePrefix("64:ff9b::/96")
	compatible = netip.MustParsePrefix("::/96")
	sixToFour  = netip.MustParsePrefix("2002::/16")
)

func internal(a netip.Addr) bool {
	a = a.WithZone("").Unmap()
	if a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsMulticast() || a.IsUnspecified() {
		return true
	}
	for _, p := range refusedPrefixes {
		if p.Contains(a) {
			return true
		}
	}
	// IPv6 forms that carry an IPv4 address are judged by that address.
	b := a.As16()
	switch {
	case nat64.Contains(a), compatible.Contains(a):
		return internal(netip.AddrFrom4([4]byte(b[12:16])))
	case sixToFour.Contains(a):
		return internal(netip.AddrFrom4([4]byte(b[2:6])))
	}
	return false
}
