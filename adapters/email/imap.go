package email

import (
	"context"
	"crypto/tls"
	"fmt"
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
	From       string // sender address
	SubjectID  string // X-Collective-Subject-ID header value
	Body       string // stripped reply text (no quoted history)
	RawHeaders string // full header block for provenance archiving
	ReceivedAt time.Time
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
// Returns (nil, nil) when InboundMode != "imap_poll" or the host is empty.
// Marks fetched messages as \Seen so they are not re-fetched on the next poll.
func PollIMAP(ctx context.Context, cfg Config) ([]InboundMsg, error) {
	if cfg.InboundMode != InboundModeIMAPPoll || cfg.IMAPHost == "" {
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
			From:       extractAddr(parsed["From"]),
			SubjectID:  parsed["X-Collective-Subject-Id"],
			Body:       StripQuoted(bodyRaw),
			RawHeaders: headerRaw,
			ReceivedAt: time.Now().UTC(),
		}
		// Also try capitalised variants (headers are case-insensitive).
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

// extractAddr extracts a bare email address from a From header.
func extractAddr(from string) string {
	if idx := strings.Index(from, "<"); idx >= 0 {
		end := strings.Index(from, ">")
		if end > idx {
			return strings.TrimSpace(from[idx+1 : end])
		}
	}
	return strings.TrimSpace(from)
}

// StripQuoted removes common email reply artefacts so only the new text remains.
// Exported for use by the notifier's inbound pipeline.
func StripQuoted(body string) string {
	lines := strings.Split(body, "\r\n")
	if len(lines) == 1 {
		lines = strings.Split(body, "\n")
	}
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "On ") && strings.HasSuffix(trim, "wrote:") {
			break
		}
		if trim == "--" || trim == "-- " {
			break
		}
		if strings.HasPrefix(line, ">") {
			break
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
