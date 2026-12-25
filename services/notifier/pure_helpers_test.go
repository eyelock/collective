package main

import (
	"testing"
)

// Channel-adapter unit tests (Subject, DeepLink, registry dispatch, per-adapter
// behaviour) live with the contract in ./channels. This file keeps the inbound
// + header-parsing helpers that remain in package main.

func TestFirstHeader(t *testing.T) {
	h := map[string][]string{
		"From":    {"  sam@collective.local  "},
		"Subject": {"Re: your question"},
		"Empty":   {},
	}
	tests := []struct {
		name  string
		names []string
		want  string
	}{
		{"single match, trimmed", []string{"From"}, "sam@collective.local"},
		{"first of several wins", []string{"Subject", "From"}, "Re: your question"},
		{"skips missing, takes present", []string{"Missing", "From"}, "sam@collective.local"},
		{"skips empty slice", []string{"Empty", "Subject"}, "Re: your question"},
		{"no match returns empty", []string{"Nope", "AlsoNope"}, ""},
		{"no names returns empty", nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := firstHeader(h, tt.names...); got != tt.want {
				t.Errorf("firstHeader(%v) = %q, want %q", tt.names, got, tt.want)
			}
		})
	}
}

func TestStripQuoted(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{"plain reply untouched", "Thanks, that helps!", "Thanks, that helps!"},
		{"trims surrounding whitespace", "  Thanks!  ", "Thanks!"},
		{
			"stops at attribution line",
			"Yes, go ahead.\n\nOn Mon, Jan 1, 2026 at 10:00 AM Kai wrote:\n> the original",
			"Yes, go ahead.",
		},
		{
			"stops at signature divider",
			"Sounds good.\n--\nSam\nPartner",
			"Sounds good.",
		},
		{
			"stops at quoted block",
			"My reply.\n> you wrote this\n> and this",
			"My reply.",
		},
		{
			"handles CRLF line endings",
			"Line one\r\nLine two\r\n> quoted",
			"Line one\nLine two",
		},
		{
			"stops at a quoted header block",
			"Agreed.\r\n\r\nFrom: Collective <noreply@example.com>\r\nSent: Monday, 1 January 2026 10:00\r\nTo: Sam\r\nSubject: A review [ref 0123456789ab]\r\n\r\nthe original",
			"Agreed.",
		},
		{
			"drops the rule above a quoted header block",
			"Agreed.\n\n________________________________\n*From:* Collective\n*Sent:* Monday\n*To:* Sam\n*Cc:* Kai\n*Subject:* A review\n\nthe original",
			"Agreed.",
		},
		{
			"keeps a From: line the member wrote",
			"From: the start this was unclear.\nSubject: the rest is fine.",
			"From: the start this was unclear.\nSubject: the rest is fine.",
		},
		{"empty stays empty", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := stripQuoted(tt.body); got != tt.want {
				t.Errorf("stripQuoted(%q) = %q, want %q", tt.body, got, tt.want)
			}
		})
	}
}

func TestInboundEnv(t *testing.T) {
	t.Run("defaults when unset", func(t *testing.T) {
		t.Setenv("GATEWAY_URL", "")
		if gw := inboundEnv(); gw != "http://localhost:7100" {
			t.Errorf("gateway default = %q", gw)
		}
	})
	t.Run("honours override", func(t *testing.T) {
		t.Setenv("GATEWAY_URL", "http://gw:7100")
		if gw := inboundEnv(); gw != "http://gw:7100" {
			t.Errorf("inboundEnv() = %q", gw)
		}
	})
}

func TestWithoutReplyToken(t *testing.T) {
	in := "From: a@example.com\r\nx-collective-reply-token: abc\r\n def\r\nSubject: re\r\n\r\n"
	want := "From: a@example.com\r\nSubject: re\r\n\r\n"
	if got := withoutReplyToken(in); got != want {
		t.Errorf("withoutReplyToken = %q, want %q", got, want)
	}
}
