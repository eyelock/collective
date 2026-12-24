package integrations

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/eyelock/collective/libs/outbound"
)

// smtpStub answers enough SMTP for the connect probe.
func smtpStub(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	serve := func(c net.Conn) {
		defer func() { _ = c.Close() }()
		_, _ = fmt.Fprint(c, "220 stub\r\n")
		for r := bufio.NewReader(c); ; {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if strings.HasPrefix(strings.ToUpper(line), "QUIT") {
				_, _ = fmt.Fprint(c, "221 bye\r\n")
				return
			}
			_, _ = fmt.Fprint(c, "250 ok\r\n")
		}
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(c)
		}
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	return port
}

// Testing the credential says so when a reply to a notification could not
// arrive, since nothing else tells an admin.
func TestProbeEmail_SaysWhenTheReplyAddressCannotBeMade(t *testing.T) {
	t.Setenv(outbound.AllowedHostsEnv, "127.0.0.1")
	port := smtpStub(t)
	for name, c := range map[string]struct {
		from, mode string
		warns      bool
	}{
		"fits":            {"noreply@x.io", "imap_poll", false},
		"too long":        {"notifications1@x.io", "imap_poll", true},
		"replies unread":  {"notifications1@x.io", "", false},
		"not a plain one": {"N <n@x.io>", "imap_poll", true},
	} {
		t.Run(name, func(t *testing.T) {
			got := integrationDeps(&fakeStore{}, false).probeAdapterCredentials(context.Background(), "c", "i", "", "email", map[string]string{
				"smtp_host": "127.0.0.1", "smtp_port": port, "smtp_security": "none",
				"from_address": c.from, "inbound_mode": c.mode, "imap_host": "imap.x.io",
			})
			if got.Status != "ok" || strings.Contains(got.Detail, "Replies by email will not arrive") != c.warns {
				t.Errorf("probe = %+v, want warning %v", got, c.warns)
			}
		})
	}
}
