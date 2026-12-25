package email

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/mail"
	"strings"
)

// A reply finds its thread by the address it is sent to: a plus-address of the
// polled mailbox, name+tag@domain.

const (
	maxLocalPartLen = 64  // RFC 5321 section 4.5.3.1.1
	maxAddressLen   = 254 // RFC 5321 section 4.5.3.1.3, less the brackets
)

// ThreadMark is the text a notification's subject carries to name its thread: a
// mail app's reply keeps it, after "Re:". It is not a secret. It is "" for an id
// too short to mark.
func ThreadMark(threadID string) string {
	const n = 12 // the last group of a UUID
	if len(threadID) < n {
		return ""
	}
	return "[ref " + threadID[len(threadID)-n:] + "]"
}

// ReplyAddress returns the mailbox's plus-address carrying tag. It fails, and
// never shortens, when mailbox is not a bare address or leaves no room for tag.
func ReplyAddress(mailbox, tag string) (string, error) {
	local, domain, ok := splitAddress(mailbox)
	a, err := mail.ParseAddress(mailbox)
	if !ok || err != nil || a.Name != "" || a.Address != mailbox ||
		strings.IndexFunc(mailbox, func(r rune) bool { return r <= ' ' || r > '~' }) >= 0 {
		return "", errors.New("the from address is not a plain email address")
	}
	if most := maxLocalPartLen - len("+") - len(tag); len(local) > most {
		return "", fmt.Errorf("the from address has %d characters before the @; replies by email need %d or fewer", len(local), most)
	}
	address := local + "+" + tag + "@" + domain
	if len(address) > maxAddressLen {
		return "", errors.New("the from address is too long to carry a reply tag")
	}
	return address, nil
}

// splitAddress splits an address at its last "@".
func splitAddress(address string) (local, domain string, ok bool) {
	at := strings.LastIndexByte(address, '@')
	if at <= 0 || at == len(address)-1 {
		return "", "", false
	}
	return address[:at], address[at+1:], true
}

// recipients reads what a reply needs from a header block: the tags of the
// mailbox's plus-addresses in To and in Cc, and whether a program sent it
// (see isAutomatic). To is read only when the message has exactly one.
func recipients(headerRaw, mailbox string) (to, cc []string, automatic bool) {
	m, err := mail.ReadMessage(strings.NewReader(headerRaw))
	if err != nil {
		return nil, nil, false
	}
	automatic = isAutomatic(m.Header)
	if len(m.Header["To"]) == 1 {
		to = plusTags(m.Header["To"][0], mailbox)
	}
	for _, field := range m.Header["Cc"] {
		cc = append(cc, plusTags(field, mailbox)...)
	}
	return to, cc, automatic
}

// isAutomatic reports whether a header block says a program wrote the message:
// Auto-Submitted (RFC 3834), or what older auto-responders send in its place.
func isAutomatic(h mail.Header) bool {
	for _, name := range []string{"Auto-Submitted", "X-Autoreply", "X-Autorespond"} {
		value, _, _ := strings.Cut(h.Get(name), ";")
		if value = strings.TrimSpace(value); value != "" && !strings.EqualFold(value, "no") {
			return true
		}
	}
	switch strings.ToLower(strings.TrimSpace(h.Get("Precedence"))) {
	case "auto_reply", "bulk", "junk":
		return true
	}
	return false
}

// plusTags returns the tags of mailbox's plus-addresses in an address list
// field. Mail systems may change an address's case, so it is not compared.
func plusTags(field, mailbox string) []string {
	local, domain, ok := splitAddress(mailbox)
	if !ok {
		return nil
	}
	// Only the addresses are used, so a display name in a charset Go does not
	// know is passed through rather than failing the parse.
	parser := mail.AddressParser{WordDecoder: &mime.WordDecoder{
		CharsetReader: func(_ string, r io.Reader) (io.Reader, error) { return r, nil },
	}}
	list, err := parser.ParseList(field)
	if err != nil {
		return nil
	}
	var tags []string
	prefix := local + "+"
	for _, a := range list {
		l, d, ok := splitAddress(a.Address)
		if ok && strings.EqualFold(d, domain) && len(l) > len(prefix) && strings.EqualFold(l[:len(prefix)], prefix) {
			tags = append(tags, l[len(prefix):])
		}
	}
	return tags
}
