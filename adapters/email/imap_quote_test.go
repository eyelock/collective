package email

import (
	"bytes"
	"context"
	"net"
	"strings"
	"testing"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
)

// pollOne puts raw in an in-memory mailbox and returns what PollIMAP reads
// from it, which is the path inbound mail takes.
func pollOne(t *testing.T, raw string) InboundMsg {
	t.Helper()
	mem := imapmemserver.New()
	user := imapmemserver.NewUser("u", "p")
	if err := user.Create("INBOX", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := user.Append("INBOX", bytes.NewReader([]byte(raw)), &imap.AppendOptions{}); err != nil {
		t.Fatal(err)
	}
	mem.AddUser(user)
	srv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		InsecureAuth: true,
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	msgs, err := PollIMAP(context.Background(), Config{
		InboundMode: InboundModeIMAPPoll, IMAPHost: host, IMAPPort: port, IMAPFolder: "INBOX",
		IMAPUsername: "u", IMAPPassword: "p", Security: SecurityNone,
	})
	if err != nil || len(msgs) != 1 {
		t.Fatalf("PollIMAP = %d messages, %v; want 1", len(msgs), err)
	}
	return msgs[0]
}

// crlf joins message lines as they travel.
func crlf(lines ...string) string { return strings.Join(lines, "\r\n") }

func TestPollIMAP_LeavesOutQuotedHeaderBlock(t *testing.T) {
	const from = "From: Collective <noreply@example.com>"
	const sent = "Sent: Friday, 25 December 2026 10:00"
	const subject = "Subject: A review [ref 0123456789ab]"
	for name, quoted := range map[string][]string{
		"sent":          {from, sent, "To: Sam <sam@example.com>", subject},
		"date":          {from, "Date: Friday, 25 December 2026 10:00", subject},
		"bold":          {"*From:* Collective", "*Sent:* Friday", "*To:* Sam", "*Subject:* A review"},
		"ruled bold":    {strings.Repeat("_", 32), "*From:* Collective", "*Sent:* Friday", "*Subject:* A review"},
		"wrapped To":    {from, sent, "To: Sam <sam@example.com>; Kim", "<kim@example.com>", subject},
		"wrapped link":  {from, sent, "To: Sam", "<mailto:sam@example.com>", subject},
		"reply-to":      {from, sent, "Reply-To: Collective <reply@example.com>", subject},
		"attachments":   {from, sent, "To: Sam", "Attachments: notes.pdf", subject},
		"cc importance": {from, sent, "To: Sam", "Cc: Kim", "Importance: High", subject},
	} {
		t.Run(name, func(t *testing.T) {
			body := append(append([]string{"Agreed.", ""}, quoted...), "", "the whole notification")
			got := pollOne(t, crlf(append([]string{
				"From: sam@example.com", "Message-ID: <1@example.com>",
				`Content-Type: multipart/alternative; boundary="b"`, "",
				"--b", "Content-Type: text/plain; charset=utf-8", "Content-Transfer-Encoding: quoted-printable", "",
			}, append(body, "--b", "Content-Type: text/html", "", "<p>Agreed.</p>", "--b--", "")...)...)).Body
			if got != "Agreed." {
				t.Errorf("Body = %q, want %q", got, "Agreed.")
			}
		})
	}
}

func TestPollIMAP_KeepsTheMembersOwnHeaderWords(t *testing.T) {
	for name, own := range map[string][]string{
		"from and subject":      {"From: the start this was unclear.", "Subject: the rest is fine."},
		"from and date":         {"From: Monday we ship.", "Date: still open."},
		"prose between":         {"From: the start this was unclear.", "Nobody said why.", "Date: still open.", "Subject: the rest."},
		"split across a gap":    {"From: the team.", "", "Date: Monday.", "Subject: budget."},
		"a sentence with colon": {"From: what I see: it works.", "Note: ship it."},
	} {
		t.Run(name, func(t *testing.T) {
			got := pollOne(t, crlf(append([]string{
				"From: sam@example.com", "Message-ID: <1@example.com>", "Content-Type: text/plain", "",
			}, own...)...)).Body
			if want := strings.Join(own, "\n"); got != want {
				t.Errorf("Body = %q, want %q", got, want)
			}
		})
	}
}
