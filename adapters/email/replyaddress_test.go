package email

import (
	"slices"
	"strings"
	"testing"
)

func TestReplyAddress(t *testing.T) {
	tag := strings.Repeat("a", 50)
	for name, c := range map[string]struct {
		mailbox string
		want    string
	}{
		"plain":                  {"noreply@example.com", "noreply+" + tag + "@example.com"},
		"13 characters just fit": {"notifications@example.com", "notifications+" + tag + "@example.com"},
		"14 characters":          {"notifications1@example.com", ""},
		"display name":           {"Collective <noreply@example.com>", ""},
		"angle brackets":         {"<noreply@example.com>", ""},
		"quoted local part":      {`"no reply"@example.com`, ""},
		"not ASCII":              {"réponses@example.com", ""},
		"line break":             {"noreply@example.com\r\nBcc: x@y.io", ""},
		"no domain":              {"noreply", ""},
		"empty":                  {"", ""},
		"domain too long":        {"noreply@" + strings.Repeat("a.", 99) + "com", ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ReplyAddress(c.mailbox, tag)
			if got != c.want || (err == nil) != (c.want != "") {
				t.Errorf("ReplyAddress = (%q, %v), want %q", got, err, c.want)
			}
		})
	}
}

func TestRecipients(t *testing.T) {
	const mailbox = "noreply@example.com"
	for name, c := range map[string]struct {
		headers string
		to, cc  []string
		auto    bool
	}{
		"reply":                     {"To: noreply+abc@example.com\r\n", []string{"abc"}, nil, false},
		"display name":              {"To: \"Collective\" <noreply+abc@example.com>\r\n", []string{"abc"}, nil, false},
		"unknown charset in a name": {"To: =?x-nope?q?n?= <noreply+abc@example.com>\r\n", []string{"abc"}, nil, false},
		"folded among others":       {"To: sam@x.io,\r\n noreply+abc@example.com\r\n", []string{"abc"}, nil, false},
		"case changed":              {"TO: NoReply+ABC@EXAMPLE.COM\r\n", []string{"ABC"}, nil, false},
		"two tags":                  {"To: noreply+abc@example.com, noreply+def@example.com\r\n", []string{"abc", "def"}, nil, false},
		"copied":                    {"To: sam@x.io\r\nCc: noreply+abc@example.com\r\n", nil, []string{"abc"}, false},
		"two To headers":            {"To: noreply+abc@example.com\r\nTo: sam@x.io\r\n", nil, nil, false},
		"untagged":                  {"To: noreply@example.com\r\n", nil, nil, false},
		"another domain":            {"To: noreply+abc@example.net\r\n", nil, nil, false},
		"another mailbox":           {"To: replies+abc@example.com\r\n", nil, nil, false},
		"address in a name only":    {"To: \"noreply+abc@example.com\" <sam@x.io>\r\n", nil, nil, false},
		"does not parse":            {"To: <<noreply+abc@example.com\r\n", nil, nil, false},
		"automatic":                 {"Auto-Submitted: auto-replied; owner-email=\"a@x.io\"\r\n", nil, nil, true},
		"not automatic":             {"Auto-Submitted: No\r\n", nil, nil, false},
		"X-Autoreply":               {"X-Autoreply: yes\r\n", nil, nil, true},
		"X-Autorespond":             {"X-Autorespond: out of office\r\n", nil, nil, true},
		"precedence auto_reply":     {"Precedence: auto_reply\r\n", nil, nil, true},
		"precedence bulk":           {"Precedence: Bulk\r\n", nil, nil, true},
		"precedence junk":           {"Precedence: junk\r\n", nil, nil, true},
		"precedence list":           {"Precedence: list\r\n", nil, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			to, cc, auto := recipients(c.headers+"\r\n", mailbox)
			if !slices.Equal(to, c.to) || !slices.Equal(cc, c.cc) || auto != c.auto {
				t.Errorf("recipients = (%q, %q, %v), want (%q, %q, %v)", to, cc, auto, c.to, c.cc, c.auto)
			}
		})
	}
}

// Only a mailbox that is read gets reply addresses.
func TestConfig_PollsInbound(t *testing.T) {
	cfg := Config{InboundMode: InboundModeIMAPPoll, IMAPHost: "x", FromAddress: "noreply@example.com"}
	if !cfg.PollsInbound() {
		t.Fatal("an IMAP poll mailbox is not polled")
	}
	for name, off := range map[string]Config{"mode": {IMAPHost: "x"}, "host": {InboundMode: InboundModeIMAPPoll}} {
		if off.PollsInbound() {
			t.Errorf("polled without its %s", name)
		}
	}
}
