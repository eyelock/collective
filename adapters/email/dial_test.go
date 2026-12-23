package email

import (
	"bufio"
	"context"
	"net"
	"net/smtp"
	"strings"
	"testing"
)

// fakeSMTP serves one plaintext session and reports the commands it was given.
func fakeSMTP(t *testing.T) (addr string, commands <-chan []string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	out := make(chan []string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		var got []string
		defer func() { out <- got }()
		r := bufio.NewReader(conn)
		reply := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
		reply("220 fake")
		inData := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if inData {
				if line == "." {
					inData = false
					reply("250 queued")
				}
				continue
			}
			verb, _, _ := strings.Cut(line, " ")
			got = append(got, verb)
			switch verb {
			case "EHLO":
				reply("250-fake\r\n250 AUTH PLAIN")
			case "AUTH":
				reply("235 ok")
			case "DATA":
				inData = true
				reply("354 go")
			case "QUIT":
				reply("221 bye")
				return
			default:
				reply("250 ok")
			}
		}
	}()
	return ln.Addr().String(), out
}

func TestSenderUsesTheConfiguredDialer(t *testing.T) {
	addr, commands := fakeSMTP(t)
	host, port, _ := net.SplitHostPort(addr)
	var dialled []string
	cfg := Config{SMTPHost: host, SMTPPort: port, Security: SecurityNone,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialled = append(dialled, address)
			return (&net.Dialer{}).DialContext(ctx, network, address)
		}}
	auth := smtp.PlainAuth("", "u", "p", host)
	if err := BuildSender(cfg)(addr, auth, "a@example.com", []string{"b@example.com"}, []byte("hi")); err != nil {
		t.Fatalf("send: %v", err)
	}
	if len(dialled) != 1 || dialled[0] != addr {
		t.Errorf("dialled = %v, want %s", dialled, addr)
	}
	if got := strings.Join(<-commands, " "); got != "EHLO AUTH MAIL RCPT DATA QUIT" {
		t.Errorf("commands = %q", got)
	}
}
