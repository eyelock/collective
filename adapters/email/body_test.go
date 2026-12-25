package email

import (
	"strconv"
	"strings"
	"testing"
)

func TestReplyText(t *testing.T) {
	part := func(headers, body string) string { return "--b\r\n" + headers + "\r\n\r\n" + body + "\r\n" }
	alternative := part("Content-Type: text/plain; charset=UTF-8", "Looks good.\r\n\r\nOn Thu, 24 Dec 2026 at 10:00, Collective <\r\nnoreply@collective.local> wrote:\r\n\r\n> quoted") +
		part("Content-Type: text/html; charset=UTF-8", "<div>Looks good.</div>") + "--b--\r\n"
	const alt = `multipart/alternative; boundary="b"`

	// Each level has its own boundary, one more level than is read.
	nested, nestedType := "plain text", "text/plain"
	for i := range maxMIMEDepth + 1 {
		boundary := strconv.Itoa(i)
		nested = "--" + boundary + "\r\nContent-Type: " + nestedType + "\r\n\r\n" + nested + "\r\n--" + boundary + "--\r\n"
		nestedType = "multipart/mixed; boundary=" + boundary
	}

	tests := []struct {
		name, contentType, encoding, body, want string
	}{
		{name: "no content type", body: "hello\r\n> old", want: "hello"},
		{name: "plain and HTML", contentType: alt, body: alternative, want: "Looks good."},
		{name: "attachments left out", contentType: "multipart/mixed; boundary=b", want: "see file", body: part("Content-Type: multipart/alternative; boundary=c",
			"--c\r\nContent-Type: text/plain\r\n\r\nsee file\r\n--c--") +
			part("Content-Type: text/plain\r\nContent-Disposition: attachment; filename=a.txt", "attached") + "--b--\r\n"},
		{name: "quoted-printable", contentType: "text/plain; charset=utf-8", encoding: "Quoted-Printable", body: "caf=C3=A9 =\r\nau lait", want: "café au lait"},
		{name: "base64", contentType: "text/plain", encoding: "base64", body: "aGVsbG8=\r\n", want: "hello"},
		{name: "windows-1252", contentType: "text/plain; charset=windows-1252", encoding: "8bit", body: "\x93yes\x94", want: "“yes”"},
		{name: "HTML only", contentType: "text/html", body: "<p>hi</p>"},
		{name: "unknown charset", contentType: "text/plain; charset=nope", body: "hi"},
		{name: "unknown encoding", contentType: "text/plain", encoding: "uuencode", body: "hi"},
		{name: "bad base64", contentType: "text/plain", encoding: "base64", body: "!!!"},
		{name: "bad content type", contentType: "text/plain; =", body: "hi"},
		{name: "no boundary", contentType: "multipart/alternative", body: alternative},
		{name: "truncated multipart", contentType: alt, body: "--b\r\nContent-Type: text/plain\r\n\r\nhi"},
		{name: "too deep", contentType: nestedType, body: nested},
		{name: "bad nested part", contentType: alt, body: part("Content-Type: multipart/mixed", "x") + "--b--\r\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := replyText(map[string]string{"Content-Type": tt.contentType, "Content-Transfer-Encoding": tt.encoding}, tt.body)
			if got != tt.want {
				t.Errorf("replyText = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestStripQuoted_MailAppShapes(t *testing.T) {
	for name, quoted := range map[string]string{
		"wrapped attribution": "On Thu, 24 Dec 2026 at 10:00, Collective <\nnoreply@collective.local> wrote:\nold",
		"address, no time":    "On 24/12/2026, Collective <noreply@collective.local>\nwrote:\nold",
		"time, no address":    "On 24/12/2026 10:00, Collective\nwrote:\nold",
		"original message":    "-----Original Message-----\nFrom: x\nold",
		"outlook rule":        strings.Repeat("_", 32) + "\n\nFrom: Collective\nold",
	} {
		if got := StripQuoted("new\n\n" + quoted); got != "new" {
			t.Errorf("%s: StripQuoted = %q, want %q", name, got, "new")
		}
	}
	for _, own := range []string{
		"On reflection\nshe wrote:",
		"On 3 points I disagree with what Sam\npreviously wrote:\nfirst, the cost",
		"On 2 of these @sam is right, whatever Kim\nfirst wrote:\nthe cost",
		"On Monday 3 things happen",
		strings.Repeat("_", 32) + "\nmore of my own",
		strings.Repeat("_", 32),
	} {
		if got := StripQuoted(own); got != own {
			t.Errorf("StripQuoted(%q) = %q, want it unchanged", own, got)
		}
	}
}
