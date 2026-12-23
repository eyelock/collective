package outbound

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"
)

func TestInternalAddresses(t *testing.T) {
	refused := []string{
		"127.0.0.1", "127.8.8.8", "::1", // loopback
		"10.1.2.3", "172.16.0.1", "172.31.255.255", "192.168.1.1", // private
		"169.254.169.254", "fe80::1", "fe80::1%en0", // link-local
		"100.64.0.1", "100.127.255.255", // shared
		"fc00::1", "fd00:ec2::254", // unique-local
		"0.0.0.0", "0.1.2.3", "::", // unspecified
		"224.0.0.1", "239.1.1.1", "ff02::1", "ff05::2", "255.255.255.255", // multicast, broadcast
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", "::ffff:169.254.169.254", // IPv4 as IPv6
		"64:ff9b::7f00:1", "64:ff9b:1::1", "2002:0a00:0001::1", "::127.0.0.1",
	}
	for _, s := range refused {
		if !internal(netip.MustParseAddr(s)) {
			t.Errorf("%s: allowed, want refused", s)
		}
	}
	public := []string{
		"8.8.8.8", "93.184.216.34", "172.32.0.1", "100.63.255.255", "100.128.0.1",
		"2606:4700:4700::1111", "::ffff:8.8.8.8", "64:ff9b::808:808", "2002:0808:0808::1",
	}
	for _, s := range public {
		a := netip.MustParseAddr(s)
		if internal(a) {
			t.Errorf("%s: refused, want allowed", s)
		}
		if err := checkAddress("tcp", netip.AddrPortFrom(a, 443).String(), nil); err != nil {
			t.Errorf("checkAddress(%s) = %v", s, err)
		}
	}
}

func TestCheckURL(t *testing.T) {
	for _, s := range []string{"https://example.com/r.git", "http://example.com:8080/r", "HTTPS://example.com/r"} {
		if err := CheckURL(s); err != nil {
			t.Errorf("CheckURL(%q) = %v, want nil", s, err)
		}
	}
	for _, s := range []string{
		"", "file:///etc", "ssh://git@example.com/r", "git://example.com/r", "git@example.com:org/r",
		"/var/repo", "./repo", "repo", "ftp://example.com/r", "https://", "https:///r", "http:example.com",
	} {
		if err := CheckURL(s); !errors.Is(err, ErrRefused) {
			t.Errorf("CheckURL(%q) = %v, want ErrRefused", s, err)
		}
	}
}

func countingServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func get(url string) error {
	resp, err := Client(5 * time.Second).Get(url)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func port(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	_, p, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestClient_RefusesAnInternalAddressAndAName(t *testing.T) {
	t.Setenv(AllowedHostsEnv, "")
	srv, hits := countingServer(t)
	// "localhost" is a name that resolves to an internal address.
	for _, url := range []string{srv.URL, "http://localhost:" + port(t, srv)} {
		if err := get(url); !errors.Is(err, ErrRefused) {
			t.Errorf("get(%s) = %v, want ErrRefused", url, err)
		}
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("server saw %d request(s)", n)
	}
}

func TestClient_AllowedHost(t *testing.T) {
	srv, hits := countingServer(t)
	t.Setenv(AllowedHostsEnv, "git.internal, 127.0.0.1")
	if err := get(srv.URL); err != nil {
		t.Fatalf("get: %v", err)
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("server saw %d request(s), want 1", n)
	}
}

func TestClient_RefusesARedirectToAnInternalAddress(t *testing.T) {
	target, hits := countingServer(t)
	// The first hop is reachable only because its host name is allowed; the
	// redirect points at an address that is not.
	first := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusFound))
	t.Cleanup(first.Close)
	t.Setenv(AllowedHostsEnv, "localhost")
	if err := get("http://localhost:" + port(t, first)); !errors.Is(err, ErrRefused) {
		t.Errorf("get = %v, want ErrRefused", err)
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("redirect target saw %d request(s)", n)
	}
}

func TestClient_IgnoresProxySettings(t *testing.T) {
	if Client(time.Second).Transport.(*http.Transport).Proxy != nil {
		t.Error("the transport has a proxy function")
	}
}

func TestDialContext_RejectsAnAddressWithoutAPort(t *testing.T) {
	if _, err := DialContext(context.Background(), "tcp", "example.com"); err == nil {
		t.Error("want an error")
	}
}
