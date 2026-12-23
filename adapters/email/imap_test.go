package email

import (
	"context"
	"testing"
)

func TestPollIMAP_NotConfigured(t *testing.T) {
	// Returns nil,nil when InboundMode is not imap_poll.
	msgs, err := PollIMAP(context.Background(), Config{})
	if err != nil || msgs != nil {
		t.Errorf("PollIMAP(zero) = %v, %v; want nil, nil", msgs, err)
	}
}

func TestPollIMAP_NoHost(t *testing.T) {
	msgs, err := PollIMAP(context.Background(), Config{InboundMode: InboundModeIMAPPoll, IMAPHost: ""})
	if err != nil || msgs != nil {
		t.Errorf("PollIMAP(no host) = %v, %v; want nil, nil", msgs, err)
	}
}

func TestImapPort_Default(t *testing.T) {
	if got := imapPort(""); got != "993" {
		t.Errorf("imapPort(\"\") = %q, want 993", got)
	}
}

func TestImapPort_Custom(t *testing.T) {
	if got := imapPort("3143"); got != "3143" {
		t.Errorf("imapPort(\"3143\") = %q, want 3143", got)
	}
}

func TestParseHeaders(t *testing.T) {
	raw := "From: sender@example.com\r\nMessage-Id: <mid@host>\r\nSubject: Hello World\r\n\r\nbody"
	h := parseHeaders(raw)
	if h["From"] != "sender@example.com" {
		t.Errorf("From = %q", h["From"])
	}
	if h["Message-Id"] != "<mid@host>" {
		t.Errorf("Message-Id = %q", h["Message-Id"])
	}
	if h["Subject"] != "Hello World" {
		t.Errorf("Subject = %q", h["Subject"])
	}
}

func TestParseHeaders_FoldedLine(t *testing.T) {
	raw := "Subject: Long\r\n subject continues\r\n\r\n"
	h := parseHeaders(raw)
	if h["Subject"] != "Long subject continues" {
		t.Errorf("Subject = %q, want folded value", h["Subject"])
	}
}

func TestParseHeaders_Empty(t *testing.T) {
	h := parseHeaders("")
	if len(h) != 0 {
		t.Errorf("expected empty map, got %v", h)
	}
}

func TestCanonicalHeader(t *testing.T) {
	cases := [][2]string{
		{"from", "From"},
		{"message-id", "Message-Id"},
		{"x-collective-subject-id", "X-Collective-Subject-Id"},
		{"content-type", "Content-Type"},
	}
	for _, c := range cases {
		if got := canonicalHeader(c[0]); got != c[1] {
			t.Errorf("canonicalHeader(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}

func TestStripAngle(t *testing.T) {
	cases := [][2]string{
		{"<mid@host>", "mid@host"},
		{"mid@host", "mid@host"},
		{"  <mid@host>  ", "mid@host"},
		{"", ""},
	}
	for _, c := range cases {
		if got := stripAngle(c[0]); got != c[1] {
			t.Errorf("stripAngle(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}

func TestFirstRef(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"<a@host> <b@host>", "a@host"},
		{"<a@host>", "a@host"},
		{"", ""},
		{"   ", ""},
	}
	for _, c := range cases {
		if got := firstRef(c.in); got != c.want {
			t.Errorf("firstRef(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestExtractAddr(t *testing.T) {
	cases := [][2]string{
		{"Sender Name <sender@example.com>", "sender@example.com"},
		{"sender@example.com", "sender@example.com"},
		{"  sender@example.com  ", "sender@example.com"},
		{"Name <addr@host>", "addr@host"},
	}
	for _, c := range cases {
		if got := extractAddr(c[0]); got != c[1] {
			t.Errorf("extractAddr(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}

func TestStripQuoted_Exported(t *testing.T) {
	cases := []struct {
		name, body, want string
	}{
		{"plain reply", "Thanks, that helps!", "Thanks, that helps!"},
		{"strips whitespace", "  Thanks!  ", "Thanks!"},
		{
			"stops at attribution line",
			"Yes.\n\nOn Mon, Jan 1, 2026 at 10:00 AM Kai wrote:\n> the original",
			"Yes.",
		},
		{
			"stops at signature divider",
			"Sounds good.\n--\nSam",
			"Sounds good.",
		},
		{
			"stops at quoted block",
			"My reply.\n> you wrote this",
			"My reply.",
		},
		{
			"handles CRLF",
			"Line one\r\nLine two\r\n> quoted",
			"Line one\nLine two",
		},
		{"empty", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := StripQuoted(c.body); got != c.want {
				t.Errorf("StripQuoted(%q) = %q, want %q", c.body, got, c.want)
			}
		})
	}
}
