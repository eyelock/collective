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
