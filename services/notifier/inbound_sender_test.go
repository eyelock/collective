package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-msgauth/dkim"

	"github.com/eyelock/collective/libs/auth"
)

var testDKIMKey = sync.OnceValue(func() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
})

func testDKIMRecord() string {
	der, err := x509.MarshalPKIXPublicKey(&testDKIMKey().PublicKey)
	if err != nil {
		panic(err)
	}
	return "v=DKIM1; k=rsa; p=" + base64.StdEncoding.EncodeToString(der)
}

// testMailbox is collective c0's mailbox, resolving every DKIM name to the test key.
func testMailbox() inboundMailbox {
	return inboundMailbox{CollectiveID: "c0", LookupTXT: func(context.Context, string) ([]string, error) {
		return []string{testDKIMRecord()}, nil
	}}
}

// threadHeaders are the header fields of a reply that is not sent to a reply
// address. The sender check does not read their values.
const threadHeaders = "X-Collective-Subject-ID: thread\r\nX-Collective-Reply-Token: token\r\nMessage-ID: <first@x.io>\r\n"

// signedMail returns a message from the given From header with the thread
// headers, all signed for domain.
func signedMail(t *testing.T, from, domain string) []byte {
	t.Helper()
	msg := "From: " + from + "\r\nTo: noreply@collective.local\r\nSubject: re\r\n" + threadHeaders + "\r\nmy reply\r\n"
	var out bytes.Buffer
	if err := dkim.Sign(&out, strings.NewReader(msg), &dkim.SignOptions{
		Domain: domain, Selector: "test", Signer: testDKIMKey(),
	}); err != nil {
		t.Fatalf("sign: %v", err)
	}
	return out.Bytes()
}

// replyFrom makes msg the reply partner would send: signed by the sender's
// domain and carrying the token issued to them for the thread.
func replyFrom(t *testing.T, signer *auth.Signer, msg inboundMessage, partner string) inboundMessage {
	t.Helper()
	_, domain, _ := strings.Cut(msg.From, "@")
	msg.Raw = signedMail(t, msg.From, domain)
	msg.ReplyToken = signer.ReplyToken("c0", partner, msg.SubjectID)
	return msg
}

func TestVerifySenderDomain(t *testing.T) {
	const from = "sam@mail.example.com"
	signed := signedMail(t, from, "example.com")
	tests := []struct {
		name string
		raw  []byte
		from string
		ok   bool
	}{
		{"signed by the sending domain", signedMail(t, from, "mail.example.com"), from, true},
		{"signed by its organisational domain", signed, from, true},
		{"signed by another domain", signedMail(t, from, "example.net"), from, false},
		{"unsigned", []byte("From: sam@mail.example.com\r\n" + threadHeaders + "\r\nmy reply\r\n"), from, false},
		{"body changed after signing", bytes.Replace(signed, []byte("my reply"), []byte("another"), 1), from, false},
		{"no single sender", signed, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := verifySenderDomain(context.Background(), tt.raw, tt.from, testMailbox().LookupTXT, "")
			if (err == nil) != tt.ok {
				t.Errorf("verifySenderDomain = %v, want ok=%v", err, tt.ok)
			}
		})
	}
}

// A reply that names its thread in headers needs one of each of the two and one
// Message-ID, and a signature that covers all three.
func TestVerifySenderDomain_ThreadHeaders(t *testing.T) {
	sign := func(t *testing.T, headerKeys ...string) []byte {
		t.Helper()
		msg := "From: sam@x.io\r\n" + threadHeaders + "\r\nmy reply\r\n"
		var out bytes.Buffer
		if err := dkim.Sign(&out, strings.NewReader(msg), &dkim.SignOptions{
			Domain: "x.io", Selector: "test", Signer: testDKIMKey(), HeaderKeys: headerKeys,
		}); err != nil {
			t.Fatalf("sign: %v", err)
		}
		return out.Bytes()
	}
	signed := sign(t, "From", "X-Collective-Subject-ID", "X-Collective-Reply-Token", "Message-ID")
	add := func(field string) []byte { return append([]byte(field+"\r\n"), signed...) }
	without := func(field string) []byte {
		if !bytes.Contains(signed, []byte(field)) {
			t.Fatalf("no %q to remove", field)
		}
		return bytes.Replace(signed, []byte(field), nil, 1)
	}
	const (
		unverified = "no valid DKIM signature from x.io covering X-Collective-Subject-ID, X-Collective-Reply-Token and Message-ID"
		fields     = "headers must hold one X-Collective-Subject-ID, X-Collective-Reply-Token and Message-ID"
	)
	for name, c := range map[string]struct {
		raw  []byte
		want string // "" when it verifies
	}{
		"all signed":           {signed, ""},
		"Subject-ID unsigned":  {sign(t, "From", "X-Collective-Reply-Token", "Message-ID"), unverified},
		"Reply-Token unsigned": {sign(t, "From", "X-Collective-Subject-ID", "Message-ID"), unverified},
		"Message-ID unsigned":  {sign(t, "From", "X-Collective-Subject-ID", "X-Collective-Reply-Token"), unverified},
		"a second Message-ID":  {add("Message-Id: <second@x.io>"), fields},
		"no Message-ID":        {without("Message-ID: <first@x.io>\r\n"), fields},
		"a second Subject-ID":  {add("x-collective-subject-id: another"), fields},
		"a second Reply-Token": {add("X-COLLECTIVE-REPLY-TOKEN: another"), fields},
		"no Subject-ID":        {without("X-Collective-Subject-ID: thread\r\n"), fields},
		"no Reply-Token":       {without("X-Collective-Reply-Token: token\r\n"), fields},
	} {
		t.Run(name, func(t *testing.T) {
			got := ""
			if err := verifySenderDomain(context.Background(), c.raw, "sam@x.io", testMailbox().LookupTXT, ""); err != nil {
				got = err.Error()
			}
			if got != c.want {
				t.Errorf("verifySenderDomain = %q, want %q", got, c.want)
			}
		})
	}
}

// A From written so that the address parser and the DKIM verifier read
// different fields must not pass.
func TestVerifySenderDomain_OneFromHeader(t *testing.T) {
	const victim = "victim@example.com"
	var signed bytes.Buffer
	msg := "From: colleague@example.com\r\nTo: noreply@collective.local\r\n" + threadHeaders + "\r\nmy reply\r\n"
	if err := dkim.Sign(&signed, strings.NewReader(msg), &dkim.SignOptions{
		Domain: "example.com", Selector: "test", Signer: testDKIMKey(),
		HeaderCanonicalization: dkim.CanonicalizationRelaxed,
	}); err != nil {
		t.Fatalf("sign: %v", err)
	}
	for name, field := range map[string]string{
		"space before the colon":  "From : ",
		"tab before the colon":    "From\t: ",
		"no-break space in name":  "From\u00a0: ",
		"second From, other case": "FROM: ",
	} {
		t.Run(name, func(t *testing.T) {
			forged := "From: " + victim + "\r\n" +
				strings.Replace(signed.String(), "From: colleague", field+"colleague", 1)
			if err := verifySenderDomain(context.Background(), []byte(forged), victim, testMailbox().LookupTXT, ""); err == nil {
				t.Error("verified a message the signer wrote from another address")
			}
		})
	}
}

func TestVerifySenderDomain_LookupDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	stalled := func(ctx context.Context, _ string) ([]string, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("lookup has no deadline")
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	// Two signatures, so that they are verified in parallel.
	one := signedMail(t, "sam@example.com", "example.com")
	sig, _, _ := bytes.Cut(one, []byte("From: "))
	raw := append(append([]byte{}, sig...), one...)
	for name, ctx := range map[string]context.Context{"caller's deadline": ctx, "own deadline": context.Background()} {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			if err := verifySenderDomain(ctx, raw, "sam@example.com", stalled, ""); err == nil {
				t.Error("verified without a key")
			}
			if took := time.Since(start); took > dkimTimeout+time.Second {
				t.Errorf("took %v", took)
			}
		})
	}
}

// A reply is posted only when its domain signed it and it carries the token
// issued to that member for that thread.
func TestProcessInbound_ConfirmsTheSender(t *testing.T) {
	signer, err := auth.GenerateSigner("http://localhost:7100")
	if err != nil {
		t.Fatal(err)
	}
	good := replyFrom(t, signer, inboundMessage{ExternalID: "email:1", Source: "email", From: "sam@x.io", SubjectID: replyThread}, "p-1")

	unsigned := good
	unsigned.Raw = []byte("From: sam@x.io\r\n" + threadHeaders + "\r\nmy reply\r\n")
	noToken := good
	noToken.Raw = unsigned.Raw // the token is checked before any key lookup
	noToken.ReplyToken = ""
	otherMember := good
	otherMember.ReplyToken = signer.ReplyToken("c0", "p-2", replyThread)
	otherThread := good
	otherThread.ReplyToken = signer.ReplyToken("c0", "p-1", "1d2e3f40-5a6b-4c7d-8e9f-0a1b2c3d4e5f")

	for name, c := range map[string]struct {
		msg  inboundMessage
		want string
	}{
		"unsigned":               {unsigned, "sender not verified: no valid DKIM signature from x.io covering X-Collective-Subject-ID, X-Collective-Reply-Token and Message-ID"},
		"no token":               {noToken, "missing or invalid reply token"},
		"another member's token": {otherMember, "missing or invalid reply token"},
		"another thread's token": {otherThread, "missing or invalid reply token"},
	} {
		t.Run(name, func(t *testing.T) {
			store := &fakeInboundStore{claimed: true, sender: "p-1", collective: "c0", kind: "review"}
			// The unreachable gateway would turn a dispatch into "error".
			status, reason := processInbound(context.Background(), discardLogger(), store, c.msg, "http://127.0.0.1:1", signer, testMailbox())
			if status != "rejected" || reason != c.want {
				t.Errorf("processInbound = (%q,%q), want rejected %q", status, reason, c.want)
			}
		})
	}
}

func TestTXTLookup_RecordsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "records")
	if err := os.WriteFile(path, []byte("e2e._domainkey.example.com v=DKIM1; p=abc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := txtLookup(path)(context.Background(), "e2e._domainkey.example.com")
	if err != nil || len(got) != 1 || got[0] != "v=DKIM1; p=abc" {
		t.Errorf("lookup = (%q, %v)", got, err)
	}
}

// onceStore claims each external id once, as the inbound_messages table does.
type onceStore struct {
	fakeInboundStore
	seen map[string]bool
}

func (s *onceStore) ClaimInbound(_ context.Context, msg inboundMessage) (bool, error) {
	if s.seen[msg.ExternalID] {
		return false, nil
	}
	s.seen[msg.ExternalID] = true
	return true, nil
}

// A reply that names its thread in headers is recognised by its Message-ID, so
// the signature has to cover it: the message is not posted under another one.
func TestProcessInbound_ThreadHeadersMessageID(t *testing.T) {
	signer, err := auth.GenerateSigner("http://localhost:7100")
	if err != nil {
		t.Fatal(err)
	}
	posts := 0
	gateway := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { posts++ }))
	defer gateway.Close()

	msg := "From: sam@x.io\r\n" + threadHeaders + "\r\nmy reply\r\n"
	var out bytes.Buffer
	if err := dkim.Sign(&out, strings.NewReader(msg), &dkim.SignOptions{
		Domain: "x.io", Selector: "test", Signer: testDKIMKey(),
		HeaderKeys: []string{"From", "X-Collective-Subject-ID", "X-Collective-Reply-Token"},
	}); err != nil {
		t.Fatalf("sign: %v", err)
	}
	store := &onceStore{
		fakeInboundStore: fakeInboundStore{sender: "p-1", collective: "c0", kind: "review"},
		seen:             map[string]bool{},
	}
	for _, id := range []string{"first@x.io", "second@x.io"} {
		in := inboundMessage{
			ExternalID: "email:" + id, Source: "email", From: "sam@x.io", SubjectID: replyThread,
			ReplyToken: signer.ReplyToken("c0", "p-1", replyThread),
			Raw:        bytes.Replace(out.Bytes(), []byte("first@x.io"), []byte(id), 1), Body: "my reply",
		}
		status, reason := processInbound(context.Background(), discardLogger(), store, in, gateway.URL, signer, testMailbox())
		t.Logf("%s: %s %q", id, status, reason)
	}
	if posts != 0 {
		t.Errorf("posted %d times, want none: the signature does not cover Message-ID", posts)
	}
}
