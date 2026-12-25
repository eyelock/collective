package email

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"mime"
	"net/mail"
	"regexp"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// InboundMsg is a single inbound email fetched via IMAP poll.
type InboundMsg struct {
	// RFC 2822 Message-ID stripped of angle-brackets — dedupe key.
	MessageID  string
	InReplyTo  string // In-Reply-To header (stripped)
	References string // first entry from References header
	From       string // sender address; empty unless From names exactly one
	SubjectID  string // X-Collective-Subject-ID header value
	ReplyToken string // X-Collective-Reply-Token header value
	// ToTags and CcTags are the tags of the mailbox's plus-addresses the
	// message was sent to; To is read only when there is exactly one.
	ToTags, CcTags []string
	Automatic      bool   // a program sent it (RFC 3834 Auto-Submitted)
	Raw            []byte // the whole message as fetched, for signature checks
	Body           string // plain text of the reply, without quoted history
	RawHeaders     string // full header block for provenance archiving
	ReceivedAt     time.Time
}

// dialIMAP opens the mailbox connection over cfg's dialer, secured as
// cfg.Security asks (implicit TLS by default).
func dialIMAP(ctx context.Context, cfg Config, addr string, tlsCfg *tls.Config) (*imapclient.Client, error) {
	opts := &imapclient.Options{TLSConfig: tlsCfg}
	switch cfg.Security {
	case SecurityNone, SecuritySTARTTLS:
		ctx, cancel := context.WithTimeout(ctx, connectTimeout)
		defer cancel()
		conn, err := cfg.dial(ctx, addr)
		if err != nil {
			return nil, err
		}
		if cfg.Security == SecuritySTARTTLS {
			return imapclient.NewStartTLS(conn, opts)
		}
		return imapclient.New(conn, opts), nil
	default:
		tlsCfg.NextProtos = []string{"imap"}
		conn, err := cfg.dialTLS(ctx, addr, tlsCfg)
		if err != nil {
			return nil, err
		}
		return imapclient.New(conn, opts), nil
	}
}

// PollIMAP fetches unseen messages from the configured IMAP mailbox.
// Returns (nil, nil) unless cfg.PollsInbound.
// Marks fetched messages as \Seen so they are not re-fetched on the next poll.
func PollIMAP(ctx context.Context, cfg Config) ([]InboundMsg, error) {
	if !cfg.PollsInbound() {
		return nil, nil
	}
	addr := cfg.IMAPHost + ":" + imapPort(cfg.IMAPPort)
	tlsCfg := &tls.Config{
		ServerName:         cfg.IMAPHost,
		InsecureSkipVerify: cfg.TLSSkipVerify, //nolint:gosec
	}
	c, err := dialIMAP(ctx, cfg, addr, tlsCfg)
	if err != nil {
		return nil, fmt.Errorf("imap dial: %w", err)
	}
	defer func() { _ = c.Logout().Wait() }()

	if err := c.Login(cfg.IMAPUsername, cfg.IMAPPassword).Wait(); err != nil {
		return nil, fmt.Errorf("imap login: %w", err)
	}

	if _, err := c.Select(cfg.IMAPFolder, nil).Wait(); err != nil {
		return nil, fmt.Errorf("imap select %s: %w", cfg.IMAPFolder, err)
	}

	criteria := &imap.SearchCriteria{NotFlag: []imap.Flag{imap.FlagSeen}}
	// Use plain SEARCH (not ESEARCH RETURN(ALL)) for broad server compatibility.
	searchData, err := c.Search(criteria, &imap.SearchOptions{}).Wait()
	if err != nil {
		return nil, fmt.Errorf("imap search: %w", err)
	}
	seqNums := searchData.AllSeqNums()
	if len(seqNums) == 0 {
		return nil, nil
	}

	headerSection := &imap.FetchItemBodySection{Specifier: imap.PartSpecifierHeader}
	textSection := &imap.FetchItemBodySection{Specifier: imap.PartSpecifierText}
	fetchOpts := &imap.FetchOptions{
		BodySection: []*imap.FetchItemBodySection{headerSection, textSection},
	}
	msgs, err := c.Fetch(searchData.All, fetchOpts).Collect()
	if err != nil {
		return nil, fmt.Errorf("imap fetch: %w", err)
	}

	out := make([]InboundMsg, 0, len(msgs))
	for _, m := range msgs {
		headerRaw := string(m.FindBodySection(headerSection))
		bodyRaw := string(m.FindBodySection(textSection))

		parsed := parseHeaders(headerRaw)
		im := InboundMsg{
			MessageID:  stripAngle(parsed["Message-Id"]),
			InReplyTo:  stripAngle(parsed["In-Reply-To"]),
			References: firstRef(parsed["References"]),
			From:       senderAddr(headerRaw),
			ReplyToken: parsed["X-Collective-Reply-Token"],
			Raw:        joinMessage(headerRaw, bodyRaw),
			SubjectID:  parsed["X-Collective-Subject-Id"],
			Body:       replyText(parsed, bodyRaw),
			RawHeaders: headerRaw,
			ReceivedAt: time.Now().UTC(),
		}
		// Also try capitalised variants (headers are case-insensitive).
		im.ToTags, im.CcTags, im.Automatic = recipients(headerRaw, cfg.FromAddress)
		if im.MessageID == "" {
			im.MessageID = stripAngle(parsed["Message-ID"])
		}
		if im.SubjectID == "" {
			im.SubjectID = parsed["X-Collective-Subject-ID"]
		}
		if im.MessageID == "" {
			continue // can't dedupe without a Message-ID; skip
		}
		out = append(out, im)

		// Mark as \Seen so the next poll skips it. Store returns *FetchCommand.
		_, _ = c.Store(imap.SeqSetNum(m.SeqNum), &imap.StoreFlags{
			Op:    imap.StoreFlagsAdd,
			Flags: []imap.Flag{imap.FlagSeen},
		}, nil).Collect()
	}
	return out, nil
}

func imapPort(p string) string {
	if p == "" {
		return "993"
	}
	return p
}

// parseHeaders returns a canonically-named header map from raw MIME header bytes.
// Handles folded (multi-line) headers per RFC 2822 §2.2.3.
func parseHeaders(raw string) map[string]string {
	out := make(map[string]string)
	lines := strings.Split(raw, "\n")
	var key, val string
	flush := func() {
		if key != "" {
			out[key] = strings.TrimSpace(val)
		}
	}
	for _, line := range lines {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			flush()
			break
		}
		if len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
			val += " " + strings.TrimSpace(line)
			continue
		}
		flush()
		idx := strings.IndexByte(line, ':')
		if idx < 0 {
			key = ""
			continue
		}
		key = canonicalHeader(line[:idx])
		val = strings.TrimSpace(line[idx+1:])
	}
	flush()
	return out
}

func canonicalHeader(h string) string {
	parts := strings.Split(strings.ToLower(h), "-")
	for i, p := range parts {
		if len(p) > 0 {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, "-")
}

func stripAngle(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "<")
	s = strings.TrimSuffix(s, ">")
	return strings.TrimSpace(s)
}

// firstRef extracts the first Message-ID from a References header.
func firstRef(refs string) string {
	refs = strings.TrimSpace(refs)
	if refs == "" {
		return ""
	}
	return stripAngle(strings.Fields(refs)[0])
}

// joinMessage rebuilds a message from its fetched header and text sections.
// Servers differ on whether the header section ends with the blank line that
// separates the two, so exactly one is written.
func joinMessage(header, body string) []byte {
	return []byte(strings.TrimRight(header, "\r\n") + "\r\n\r\n" + body)
}

// senderAddr returns the address in the message's From header. It is empty when
// the message has no From header or more than one, or the header does not parse
// as exactly one address.
func senderAddr(headerRaw string) string {
	m, err := mail.ReadMessage(strings.NewReader(headerRaw))
	if err != nil || len(m.Header["From"]) != 1 {
		return ""
	}
	// Only the address is used, so a display name in a charset Go does not
	// know is passed through rather than failing the parse.
	parser := mail.AddressParser{WordDecoder: &mime.WordDecoder{
		CharsetReader: func(_ string, r io.Reader) (io.Reader, error) { return r, nil },
	}}
	list, err := parser.ParseList(m.Header["From"][0])
	if err != nil || len(list) != 1 {
		return ""
	}
	return list[0].Address
}

// StripQuoted removes common email reply artefacts so only the new text remains.
// Exported for use by the notifier's inbound pipeline.
func StripQuoted(body string) string {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if trim == "--" || trim == "-- " || strings.HasPrefix(line, ">") ||
			startsQuote(trim, lines[i+1:]) || quoteHeaderBlock(trim, lines[i+1:]) {
			break
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// startsQuote reports whether a line, with the lines after it, introduces the
// quoted original: an "On <date>, <name> wrote:" attribution, which mail apps
// may wrap onto a second line, or an Outlook-style separator. Two lines are
// read as one attribution only when they carry a date and an address or a time,
// so that a member's own "On ... / ... wrote:" is kept.
func startsQuote(line string, rest []string) bool {
	if strings.HasPrefix(line, "-----Original Message-----") {
		return true
	}
	if len(line) >= 20 && strings.Trim(line, "_") == "" {
		for _, next := range rest {
			if next = strings.TrimSpace(next); next != "" {
				name, ok := headerField(next)
				return ok && name == "from"
			}
		}
		return false
	}
	if !strings.HasPrefix(line, "On ") {
		return false
	}
	if strings.HasSuffix(line, "wrote:") {
		return true
	}
	if len(rest) == 0 {
		return false
	}
	next := strings.TrimSpace(rest[0])
	return strings.HasSuffix(next, "wrote:") && strings.ContainsAny(line, "0123456789") &&
		addressOrTime.MatchString(line+"\n"+next)
}

// quoteHeaderBlock reports whether line, with the lines after it, opens the
// header block a mail app puts above the message it quotes: From:, then more
// header fields, up to a blank line, among which are the date and the subject.
// An address or file list may wrap onto lines of its own. A "From:" the member
// wrote is not such a block.
func quoteHeaderBlock(line string, rest []string) bool {
	last, ok := headerField(line)
	if !ok || last != "from" {
		return false
	}
	var dated, subject bool
	for _, next := range rest {
		if next = strings.TrimSpace(next); next == "" {
			break
		}
		name, ok := headerField(next)
		switch {
		case ok && (name == "sent" || name == "date"):
			dated, last = true, name
		case ok && name == "subject":
			subject, last = true, name
		case ok && (isListField(name) || name == "importance" || name == "sensitivity"):
			last = name
		case isListField(last) || (last == "from" && strings.Contains(next, "@")):
			// the rest of a wrapped line
		default:
			return false
		}
		if dated && subject {
			return true
		}
	}
	return false
}

// headerField returns the lower-cased name of a "Name: value" line, which a mail
// app may set in bold ("*Name:* value").
func headerField(line string) (string, bool) {
	name, _, ok := strings.Cut(line, ":")
	return strings.ToLower(strings.Trim(name, "*")), ok
}

// isListField reports whether a header's value is a list, long enough to wrap.
func isListField(name string) bool {
	switch name {
	case "to", "cc", "bcc", "reply-to", "attachments":
		return true
	}
	return false
}

// addressOrTime matches an email address or a clock time.
var addressOrTime = regexp.MustCompile(`[^\s@]@[^\s@]|\d{1,2}:\d{2}`)
