package main

import (
	"bytes"
	"context"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/emersion/go-msgauth/dkim"

	emailadapter "github.com/eyelock/collective/adapters/email"
	"github.com/eyelock/collective/libs/auth"
)

const (
	replyThread = "7b0c9a52-3f1e-4d8a-9c64-2f5b1e0a7d33"
	otherThread = "1d2e3f40-5a6b-4c7d-8e9f-0a1b2c3d4e5f"
)

// senderStore records which collective the sender was looked up in.
type senderStore struct {
	fakeInboundStore
	lookedIn, finSubject string
}

func (s *senderStore) LookupSender(ctx context.Context, source, from, in string) (string, string, error) {
	s.lookedIn = in
	return s.fakeInboundStore.LookupSender(ctx, source, from, in)
}

func (s *senderStore) FinalizeInbound(ctx context.Context, msg inboundMessage, status, reason, sender, coll string) (string, string) {
	s.finSubject = msg.SubjectID
	return s.fakeInboundStore.FinalizeInbound(ctx, msg, status, reason, sender, coll)
}

func newSenderStore() *senderStore {
	return &senderStore{fakeInboundStore: fakeInboundStore{claimed: true, sender: "p-1", collective: "c0", kind: "review"}}
}

func replyTagFor(t *testing.T, signer *auth.Signer, partner, thread string) string {
	t.Helper()
	tag, err := signer.ReplyTag("c0", partner, thread)
	if err != nil {
		t.Fatal(err)
	}
	return tag
}

// signedReply is a mail app's reply from sam@x.io whose signature covers the
// header fields named.
func signedReply(t *testing.T, headerKeys ...string) []byte {
	t.Helper()
	return signedReplyWithSubject(t, "re", headerKeys...)
}

func signedReplyWithSubject(t *testing.T, subject string, headerKeys ...string) []byte {
	t.Helper()
	msg := "From: sam@x.io\r\nTo: noreply@collective.local\r\nSubject: " + subject + "\r\n" +
		"Message-ID: <app@x.io>\r\n\r\nmy reply\r\n"
	var out bytes.Buffer
	if err := dkim.Sign(&out, strings.NewReader(msg), &dkim.SignOptions{
		Domain: "x.io", Selector: "test", Signer: testDKIMKey(), HeaderKeys: headerKeys,
	}); err != nil {
		t.Fatalf("sign: %v", err)
	}
	return out.Bytes()
}

// mailAppReply is a reply as a mail app sends it: signed by the sender's domain,
// to the reply address, with no X-Collective header.
func mailAppReply(t *testing.T, tags ...string) inboundMessage {
	t.Helper()
	return inboundMessage{
		ExternalID: "email:app", Source: "email", From: "sam@x.io",
		ToTags: tags, InReplyTo: "n@x.io", References: "n@x.io",
		Raw: signedReply(t, "From", "To", "Subject", "Message-ID"), Body: "my reply",
		RawHeaders: "From: sam@x.io\r\n",
	}
}

func TestProcessInbound_ReplyAddress(t *testing.T) {
	signer, err := auth.GenerateSigner("http://localhost:7100")
	if err != nil {
		t.Fatal(err)
	}
	tag := replyTagFor(t, signer, "p-1", replyThread)
	var posted string
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		posted = string(b)
	}))
	defer gateway.Close()

	msg := mailAppReply(t, tag)
	// A client that quotes the original without ">" leaves the address in the text.
	msg.Body = "my reply\nTo: noreply+" + tag + "@collective.local\nref " + tag
	msg.RawHeaders = "From: sam@x.io\r\nTo: <noreply+" + tag + "@collective.local>\r\n" +
		"Delivered-To: noreply+" + strings.ToUpper(tag) + "@collective.local\r\n" +
		"X-Original-To: noreply+" + tag + "@collective.local\r\nReturn-Path: <b+noreply=" + tag + "=collective.local@y.io>\r\n" +
		"Cc: noreply+" + replyTagFor(t, signer, "p-2", replyThread) + "@collective.local\r\n"

	store := newSenderStore()
	status, reason := processInbound(context.Background(), discardLogger(), store, msg, gateway.URL, signer, testMailbox())
	if status != "processed" {
		t.Fatalf("processInbound = (%q,%q), want processed", status, reason)
	}
	if store.finSubject != replyThread || store.finSender != "p-1" || store.lookedIn != "c0" {
		t.Errorf("thread %q, sender %q, looked up in %q", store.finSubject, store.finSender, store.lookedIn)
	}
	for _, want := range []string{`"subject_id":"` + replyThread + `"`, `"caller_partner":"p-1"`, "my reply", "noreply+redacted@"} {
		if !strings.Contains(posted, want) {
			t.Errorf("dispatch lacks %q: %s", want, posted)
		}
	}
	if strings.Contains(strings.ToLower(posted), tag) {
		t.Errorf("dispatch carries the token: %s", posted)
	}
}

func TestProcessInbound_ReplyAddressRefusals(t *testing.T) {
	signer, err := auth.GenerateSigner("http://localhost:7100")
	if err != nil {
		t.Fatal(err)
	}
	other, err := auth.GenerateSigner("http://localhost:7100")
	if err != nil {
		t.Fatal(err)
	}
	tag := replyTagFor(t, signer, "p-1", replyThread)
	elsewhere := replyTagFor(t, signer, "p-1", otherThread)
	last := byte('1')
	if tag[len(tag)-1] == last {
		last = '2'
	}

	with := func(tags []string, change func(*inboundMessage)) inboundMessage {
		msg := mailAppReply(t, tags...)
		if change != nil {
			change(&msg)
		}
		return msg
	}
	unsigned := func(m *inboundMessage) { m.Raw = []byte("From: sam@x.io\r\n\r\nmy reply\r\n") }
	const badToken = "missing or invalid reply token"

	for name, c := range map[string]struct {
		msg  inboundMessage
		want string
	}{
		// Unsigned too: the token is refused before any key is looked up.
		"tampered token":            {with([]string{tag[:len(tag)-1] + string(last)}, unsigned), badToken},
		"another member's address":  {with([]string{replyTagFor(t, signer, "p-2", replyThread)}, unsigned), badToken},
		"a token for another key":   {with([]string{replyTagFor(t, other, "p-1", replyThread)}, unsigned), badToken},
		"another thread in the tag": {with([]string{elsewhere[:20] + tag[20:]}, unsigned), badToken},
		"unsigned":                  {with([]string{tag}, unsigned), "sender not verified: headers must hold one To, Subject and Message-ID"},
		"two reply addresses":       {with([]string{tag, elsewhere}, nil), "more than one reply address"},
		"a second one in Cc": {with([]string{tag}, func(m *inboundMessage) { m.CcTags = []string{elsewhere} }),
			"more than one reply address"},
		"reply address only in Cc": {with(nil, func(m *inboundMessage) { m.CcTags = []string{tag} }),
			"missing X-Collective-Subject-ID header or reply address"},
		"another plus-address": {with([]string{"news"}, nil), "missing X-Collective-Subject-ID header or reply address"},
		"subject header for another thread": {with([]string{tag}, func(m *inboundMessage) { m.SubjectID = otherThread }),
			"reply address and X-Collective-Subject-ID name different threads"},
		"automatic reply": {with([]string{tag}, func(m *inboundMessage) { m.Automatic = true }), "automatic reply"},
	} {
		t.Run(name, func(t *testing.T) {
			store := newSenderStore()
			mailbox := testMailbox()
			lookups := 0
			lookup := mailbox.LookupTXT
			mailbox.LookupTXT = func(ctx context.Context, n string) ([]string, error) {
				lookups++
				return lookup(ctx, n)
			}
			// The unreachable gateway would turn a dispatch into "error".
			status, reason := processInbound(context.Background(), discardLogger(), store, c.msg, "http://127.0.0.1:1", signer, mailbox)
			if status != "rejected" || reason != c.want {
				t.Errorf("processInbound = (%q,%q), want rejected %q", status, reason, c.want)
			}
			if lookups != 0 {
				t.Errorf("%d key lookups for a refused reply", lookups)
			}
		})
	}
}

// Mail systems may change an address's case, and list one address twice.
func TestReplyTag_CaseAndRepeats(t *testing.T) {
	signer, err := auth.GenerateSigner("http://localhost:7100")
	if err != nil {
		t.Fatal(err)
	}
	tag := replyTagFor(t, signer, "p-1", replyThread)
	got, thread, several := replyTag([]string{strings.ToUpper(tag), tag, "news"}, []string{tag})
	if got != tag || thread != replyThread || several {
		t.Errorf("replyTag = (%q, %q, %v)", got, thread, several)
	}
}

// A signature that leaves To out must cover a subject carrying the mark of the
// thread the reply address names.
func TestVerifySenderDomain_ThreadMark(t *testing.T) {
	mark := emailadapter.ThreadMark(replyThread)
	marked := "Re: New review turn " + mark
	noTo := []string{"From", "Subject", "Message-ID"}
	for name, c := range map[string]struct {
		subject string
		keys    []string
		ok      bool
	}{
		"mark, To unsigned":        {marked, noTo, true},
		"mark in another case":     {strings.ToUpper(marked), noTo, true},
		"mark, RFC 2047 encoded":   {mime.BEncoding.Encode("utf-8", "Re: café "+mark), noTo, true},
		"mark, unknown charset":    {"=?x-unknown?q?Re:?= " + mark, noTo, true},
		"To signed, mark removed":  {"Re: hello", []string{"From", "To", "Message-ID"}, true},
		"neither To nor the mark":  {"Re: New review turn", noTo, false},
		"another thread's mark":    {"Re: " + emailadapter.ThreadMark(otherThread), noTo, false},
		"mark in unsigned Subject": {marked, []string{"From", "Message-ID"}, false},
		"Message-ID unsigned":      {marked, []string{"From", "Subject"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			raw := signedReplyWithSubject(t, c.subject, c.keys...)
			err := verifySenderDomain(context.Background(), raw, "sam@x.io", testMailbox().LookupTXT, replyThread)
			if (err == nil) != c.ok {
				t.Errorf("verifySenderDomain = %v, want accepted %v", err, c.ok)
			}
		})
	}
}

// A reply routed by its address needs one To, Subject and Message-ID, and a
// signature that covers Message-ID. The header-token route asks for neither.
func TestVerifySenderDomain_ByAddress(t *testing.T) {
	signed := signedReply(t, "From", "To", "Subject", "Message-ID")
	change := func(old, replacement string) []byte {
		if !bytes.Contains(signed, []byte(old)) {
			t.Fatalf("no %q to change", old)
		}
		return bytes.Replace(signed, []byte(old), []byte(replacement), 1)
	}
	add := func(field string) []byte { return append([]byte(field+"\r\n"), signed...) }
	const (
		unverified = "no valid DKIM signature from x.io covering Message-ID, and To or a subject with the thread's mark"
		fields     = "headers must hold one To, Subject and Message-ID"
	)
	for name, c := range map[string]struct {
		raw  []byte
		want string // "" when it verifies
	}{
		"as signed":            {signed, ""},
		"To rewritten":         {change("To: noreply@", "To: another@"), unverified},
		"Message-ID rewritten": {change("<app@x.io>", "<new@x.io>"), unverified},
		"Message-ID unsigned":  {signedReply(t, "From", "To", "Subject"), unverified},
		"a second To":          {add("To: another@collective.local"), fields},
		"a second Subject":     {add("SUBJECT: another"), fields},
		"a second Message-ID":  {add("Message-Id: <new@x.io>"), fields},
		"no Message-ID":        {change("Message-ID: <app@x.io>\r\n", ""), fields},
		"space before a colon": {add("Subject : another"), "headers must name one sender, in well-formed fields"},
	} {
		t.Run(name, func(t *testing.T) {
			got := ""
			if err := verifySenderDomain(context.Background(), c.raw, "sam@x.io", testMailbox().LookupTXT, replyThread); err != nil {
				got = err.Error()
			}
			if got != c.want {
				t.Errorf("verifySenderDomain = %q, want %q", got, c.want)
			}
		})
	}
	unsigned := signedReply(t, "From", "To", "Subject")
	if err := verifySenderDomain(context.Background(), unsigned, "sam@x.io", testMailbox().LookupTXT, ""); err != nil {
		t.Errorf("header-token route: %v", err)
	}
}
