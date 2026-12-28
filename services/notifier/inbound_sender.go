package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/mail"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-msgauth/dkim"
	"golang.org/x/net/publicsuffix"

	emailadapter "github.com/eyelock/collective/adapters/email"
)

// inboundMailbox is what the pipeline knows about the mailbox a message was
// received in.
type inboundMailbox struct {
	CollectiveID string
	// LookupTXT resolves the DKIM key records.
	LookupTXT func(ctx context.Context, name string) ([]string, error)
}

// maxSignatures bounds the key lookups one message can cause.
const maxSignatures = 5

// dkimTimeout bounds the time one message's key lookups can take, together.
const dkimTimeout = 5 * time.Second

// verifySenderDomain requires a valid DKIM signature, over the whole message,
// from a domain aligned with the From address (RFC 7489 relaxed alignment:
// the same organisational domain). The message must have exactly one From
// header. Key lookups share ctx's deadline, at most dkimTimeout.
//
// A reply routed by the address it was sent to names its thread in thread, which
// is otherwise "". Every reply must have exactly one Message-ID, which is what it
// is recognised by when seen again, and the signature accepted must cover it.
//
// A reply routed by its address must also have exactly one To and Subject, and
// the signature must tie the message to the thread: by covering To, or by
// covering a Subject that carries the thread's mark.
//
// Any other reply names its thread in the X-Collective-Subject-ID header and
// carries its token in X-Collective-Reply-Token. It must have exactly one of
// each, and the signature must cover both.
func verifySenderDomain(ctx context.Context, raw []byte, from string, lookupTXT func(context.Context, string) ([]string, error), thread string) error {
	byAddress := thread != ""
	at := strings.LastIndexByte(from, '@')
	if at < 0 {
		return errors.New("no single sender address")
	}
	domain := from[at+1:]
	if !oneOfEach(raw, "From") {
		return errors.New("headers must name one sender, in well-formed fields")
	}
	if byAddress && !oneOfEach(raw, "To", "Subject", "Message-ID") {
		return errors.New("headers must hold one To, Subject and Message-ID")
	}
	if !byAddress && !oneOfEach(raw, "X-Collective-Subject-ID", "X-Collective-Reply-Token", "Message-ID") {
		return errors.New("headers must hold one X-Collective-Subject-ID, X-Collective-Reply-Token and Message-ID")
	}
	ctx, cancel := context.WithTimeout(ctx, dkimTimeout)
	defer cancel()
	lookup := func(name string) ([]string, error) { return lookupTXT(ctx, name) }
	verifications, err := dkim.VerifyWithOptions(bytes.NewReader(raw),
		&dkim.VerifyOptions{LookupTXT: lookup, MaxVerifications: maxSignatures})
	if err != nil && !errors.Is(err, dkim.ErrTooManySignatures) {
		return errors.New("signature could not be read")
	}
	marked := byAddress && subjectCarries(raw, emailadapter.ThreadMark(thread))
	for _, v := range verifications {
		if v.Err != nil || !aligned(v.Domain, domain) {
			continue
		}
		var tied bool
		if byAddress {
			tied = covers(v, "To") || marked && covers(v, "Subject")
		} else {
			tied = covers(v, "X-Collective-Subject-ID") && covers(v, "X-Collective-Reply-Token")
		}
		if tied && covers(v, "Message-ID") {
			return nil
		}
	}
	if byAddress {
		return errors.New("no valid DKIM signature from " + domain + " covering Message-ID, and To or a subject with the thread's mark")
	}
	return errors.New("no valid DKIM signature from " + domain + " covering X-Collective-Subject-ID, X-Collective-Reply-Token and Message-ID")
}

// subjectCarries reports whether the message's subject, with any RFC 2047
// encoding decoded, holds mark. Mail apps may change the mark's case.
func subjectCarries(raw []byte, mark string) bool {
	m, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil || mark == "" {
		return false
	}
	// The mark is ASCII, so a charset Go does not know is passed through.
	decoder := mime.WordDecoder{CharsetReader: func(_ string, r io.Reader) (io.Reader, error) { return r, nil }}
	subject, err := decoder.DecodeHeader(m.Header.Get("Subject"))
	return err == nil && strings.Contains(strings.ToLower(subject), strings.ToLower(mark))
}

// covers reports whether a signature lists the header field as signed.
func covers(v *dkim.Verification, field string) bool {
	return slices.ContainsFunc(v.HeaderKeys, func(k string) bool { return strings.EqualFold(k, field) })
}

// oneOfEach reports whether the header block has exactly one field of each name
// given and no field whose name the address parser and the DKIM verifier could
// read differently: a name is printable ASCII with no space before the colon
// (RFC 5322 section 2.2).
func oneOfEach(raw []byte, names ...string) bool {
	count := make([]int, len(names))
	for i, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			break
		}
		if i > 0 && (line[0] == ' ' || line[0] == '\t') {
			continue
		}
		name, _, ok := strings.Cut(line, ":")
		if !ok || name == "" || strings.IndexFunc(name, func(r rune) bool { return r < '!' || r > '~' }) >= 0 {
			return false
		}
		for j, want := range names {
			if strings.EqualFold(name, want) {
				count[j]++
			}
		}
	}
	return !slices.ContainsFunc(count, func(n int) bool { return n != 1 })
}

// aligned reports whether two domains share an organisational domain.
func aligned(signing, from string) bool {
	a, errA := organisationalDomain(signing)
	b, errB := organisationalDomain(from)
	return errA == nil && errB == nil && a == b
}

func organisationalDomain(domain string) (string, error) {
	return publicsuffix.EffectiveTLDPlusOne(strings.TrimSuffix(strings.ToLower(domain), "."))
}

// txtLookup returns the resolver for DKIM key records. A development stack has
// no DNS for its test domains, so recordsFile (INBOUND_DKIM_RECORDS_FILE) may
// name a file of "<name> <record>" lines that answers for the names in it; it
// is read on each lookup. Every other name goes to DNS.
func txtLookup(recordsFile string) func(context.Context, string) ([]string, error) {
	if recordsFile == "" {
		return net.DefaultResolver.LookupTXT
	}
	return func(ctx context.Context, name string) ([]string, error) {
		b, err := os.ReadFile(recordsFile) //nolint:gosec // operator-supplied path
		if err == nil {
			for _, line := range strings.Split(string(b), "\n") {
				if n, record, ok := strings.Cut(line, " "); ok && n == name {
					return []string{record}, nil
				}
			}
		}
		return net.DefaultResolver.LookupTXT(ctx, name)
	}
}
