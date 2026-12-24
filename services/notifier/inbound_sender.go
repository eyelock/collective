package main

import (
	"bytes"
	"errors"
	"net"
	"os"
	"strings"

	"github.com/emersion/go-msgauth/dkim"
	"golang.org/x/net/publicsuffix"
)

// inboundMailbox is what the pipeline knows about the mailbox a message was
// received in.
type inboundMailbox struct {
	CollectiveID string
	// LookupTXT resolves the DKIM key records.
	LookupTXT func(name string) ([]string, error)
}

// maxSignatures bounds the key lookups one message can cause.
const maxSignatures = 5

// verifySenderDomain requires a valid DKIM signature, over the whole message,
// from a domain aligned with the From address (RFC 7489 relaxed alignment:
// the same organisational domain).
func verifySenderDomain(raw []byte, from string, lookupTXT func(string) ([]string, error)) error {
	at := strings.LastIndexByte(from, '@')
	if at < 0 {
		return errors.New("no single sender address")
	}
	domain := from[at+1:]
	verifications, err := dkim.VerifyWithOptions(bytes.NewReader(raw),
		&dkim.VerifyOptions{LookupTXT: lookupTXT, MaxVerifications: maxSignatures})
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
func txtLookup(recordsFile string) func(string) ([]string, error) {
	if recordsFile == "" {
		return net.LookupTXT
	}
	return func(name string) ([]string, error) {
		b, err := os.ReadFile(recordsFile) //nolint:gosec // operator-supplied path
		if err == nil {
			for _, line := range strings.Split(string(b), "\n") {
				if n, record, ok := strings.Cut(line, " "); ok && n == name {
					return []string{record}, nil
				}
			}
		}
		return net.LookupTXT(name)
	}
}
