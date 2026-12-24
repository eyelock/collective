package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"time"

	"github.com/emersion/go-msgauth/dkim"
	"golang.org/x/net/publicsuffix"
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
func verifySenderDomain(ctx context.Context, raw []byte, from string, lookupTXT func(context.Context, string) ([]string, error)) error {
	at := strings.LastIndexByte(from, '@')
	if at < 0 {
		return errors.New("no single sender address")
	}
	domain := from[at+1:]
	if !oneFromHeader(raw) {
		return errors.New("headers must name one sender, in well-formed fields")
	}
	ctx, cancel := context.WithTimeout(ctx, dkimTimeout)
	defer cancel()
	lookup := func(name string) ([]string, error) { return lookupTXT(ctx, name) }
	verifications, err := dkim.VerifyWithOptions(bytes.NewReader(raw),
		&dkim.VerifyOptions{LookupTXT: lookup, MaxVerifications: maxSignatures})
	if err != nil && !errors.Is(err, dkim.ErrTooManySignatures) {
		return errors.New("signature could not be read")
	}
	for _, v := range verifications {
		if v.Err == nil && aligned(v.Domain, domain) {
			return nil
		}
	}
	return errors.New("no valid DKIM signature from " + domain)
}

// oneFromHeader reports whether the header block has exactly one From field and
// no field whose name the address parser and the DKIM verifier could read
// differently: a name is printable ASCII with no space before the colon
// (RFC 5322 section 2.2).
func oneFromHeader(raw []byte) bool {
	froms := 0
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
		if strings.EqualFold(name, "From") {
			froms++
		}
	}
	return froms == 1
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
