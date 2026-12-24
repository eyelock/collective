// Package email implements domain/discussion.DiscussionAdapter for email
// (ADR-0066 slice 3). It is the first "remote-storage" adapter — content lives
// in the Partner's inbox, not in Collective tables; the spine holds stubs only.
//
// Drive direction (Collective-origin):
//   - OpenThread  — sends an initial email; ContainerRef.Ref is the To: address.
//   - PostMessage — sends a reply; Metadata.Attributes["to"] is the To: address.
//   - EditMessage / DeleteMessage / ArchiveThread — ErrUnsupported.
//
// Observe direction (external-origin):
//   - StartIngress — no-op; the notifier's IMAP poll handles inbound email and
//     routes "discussion" dispatches to the gateway (ADR-0038 / inbound.go).
//
// Inbound replies are routed back to the spine via the gateway's
// POST /v1/internal/dispatch endpoint once the notifier's routeInbound
// includes "discussion" in its allowed kinds.
//
// Email threading uses standard RFC 2822 headers: Message-ID on every send;
// In-Reply-To + References on replies. X-Collective-Subject-ID carries the
// spine ID so inbound replies can be correlated.
package email

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/smtp"
	"strings"
	"time"

	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/discussion"
)

// Security modes for SMTP connections (ADR-0102 §2).
const (
	SecurityNone     = "none"     // plain SMTP, no encryption
	SecuritySTARTTLS = "starttls" // opportunistic STARTTLS upgrade
	SecurityTLS      = "tls"      // implicit TLS from the first byte (port 465)
)

// Config holds the per-instance SMTP+IMAP credential set (ADR-0102 §2+§4).
// Every field maps 1:1 to an integration row credential key.
type Config struct {
	// SMTP (outbound)
	SMTPHost      string // smtp_host
	SMTPPort      string // smtp_port (587 / 465 / 25 / 1025)
	Security      string // smtp_security: "none" | "starttls" | "tls"
	Username      string // smtp_username (distinct from FromAddress)
	Password      string // smtp_password
	FromAddress   string // from_address
	FromName      string // from_name (optional display name)
	ReplyTo       string // reply_to (optional)
	TLSSkipVerify bool   // tls_skip_verify — self-signed escape hatch

	// IMAP (inbound, ADR-0102 §4)
	InboundMode  string // inbound_mode: "none" | "imap_poll"
	IMAPHost     string // imap_host
	IMAPPort     string // imap_port (default 993)
	IMAPUsername string // imap_username
	IMAPPassword string // imap_password
	IMAPFolder   string // imap_folder (default "INBOX")

	// Dial opens every SMTP and IMAP connection. The hosts above are supplied
	// by members, so a service sets a dialer that enforces its address rule.
	// Nil dials directly, for this module's own tests.
	Dial DialFunc
}

// DialFunc has the signature of net.Dialer.DialContext.
type DialFunc func(ctx context.Context, network, address string) (net.Conn, error)

func (c Config) dial(ctx context.Context, address string) (net.Conn, error) {
	if c.Dial != nil {
		return c.Dial(ctx, "tcp", address)
	}
	return (&net.Dialer{}).DialContext(ctx, "tcp", address)
}

// connectTimeout bounds opening a connection and its TLS handshake.
const connectTimeout = 30 * time.Second

func (c Config) dialTLS(ctx context.Context, address string, tlsCfg *tls.Config) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	conn, err := c.dial(ctx, address)
	if err != nil {
		return nil, err
	}
	tlsConn := tls.Client(conn, tlsCfg)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return tlsConn, nil
}

// InboundModeIMAPPoll is the v1 inbound mode for IMAP polling.
const InboundModeIMAPPoll = "imap_poll"

// PollsInbound reports whether the platform reads replies from this mailbox.
func (c Config) PollsInbound() bool {
	return c.InboundMode == InboundModeIMAPPoll && c.IMAPHost != ""
}

// ConfigFromCreds builds a Config from an integration credential map so gateway
// fanout and the notifier can construct an Adapter from stored encrypted creds.
func ConfigFromCreds(creds map[string]string) Config {
	folder := creds["imap_folder"]
	if folder == "" {
		folder = "INBOX"
	}
	return Config{
		SMTPHost:      creds["smtp_host"],
		SMTPPort:      creds["smtp_port"],
		Security:      creds["smtp_security"],
		Username:      creds["smtp_username"],
		Password:      creds["smtp_password"],
		FromAddress:   creds["from_address"],
		FromName:      creds["from_name"],
		ReplyTo:       creds["reply_to"],
		TLSSkipVerify: creds["tls_skip_verify"] == "true",
		InboundMode:   creds["inbound_mode"],
		IMAPHost:      creds["imap_host"],
		IMAPPort:      creds["imap_port"],
		IMAPUsername:  creds["imap_username"],
		IMAPPassword:  creds["imap_password"],
		IMAPFolder:    folder,
	}
}

// SendMailFunc is the SMTP seam. The production constructor resolves it from
// Config.Security; tests inject a stub to capture the composed message.
type SendMailFunc func(addr string, a smtp.Auth, from string, to []string, msg []byte) error

// Adapter implements domain/discussion.DiscussionAdapter over SMTP.
type Adapter struct {
	cfg      Config
	sendMail SendMailFunc
}

// NewAdapter builds an Adapter from cfg. A nil sendMail selects the real
// sender appropriate for cfg.Security; pass a non-nil value to override (tests).
func NewAdapter(cfg Config, sendMail SendMailFunc) *Adapter {
	if sendMail == nil {
		sendMail = buildSender(cfg)
	}
	return &Adapter{cfg: cfg, sendMail: sendMail}
}

// BuildSender returns the real SendMailFunc appropriate for cfg.Security.
// Exported for use by the notifier's channel adapter, which composes its own
// notification body but needs the same TLS/auth dialing logic.
func BuildSender(cfg Config) SendMailFunc { return buildSender(cfg) }

// buildSender returns the real SendMailFunc for the given Config.
// - "tls"      — dials with crypto/tls first (implicit TLS, port 465)
// - "starttls" — plain dial then smtp.SendMail (negotiates STARTTLS via EHLO)
// - "none"     — plain dial, no encryption (dev / relay on loopback)
func buildSender(cfg Config) SendMailFunc {
	addr := cfg.SMTPHost + ":" + cfg.SMTPPort
	tlsCfg := &tls.Config{
		ServerName:         cfg.SMTPHost,
		InsecureSkipVerify: cfg.TLSSkipVerify, //nolint:gosec // operator escape hatch
	}

	switch cfg.Security {
	case SecurityTLS:
		return func(_ string, auth smtp.Auth, from string, to []string, msg []byte) error {
			conn, err := cfg.dialTLS(context.Background(), addr, tlsCfg)
			if err != nil {
				return fmt.Errorf("smtp tls dial: %w", err)
			}
			c, err := smtp.NewClient(conn, cfg.SMTPHost)
			if err != nil {
				return fmt.Errorf("smtp new client: %w", err)
			}
			defer func() { _ = c.Quit() }()
			if auth != nil {
				if err := c.Auth(auth); err != nil {
					return fmt.Errorf("smtp auth: %w", err)
				}
			}
			return transmit(c, from, to, msg)
		}
	default:
		// "starttls" and "none": as smtp.SendMail, over cfg's dialer. STARTTLS
		// is negotiated when the server offers it; for "none" it won't.
		return func(addr string, auth smtp.Auth, from string, to []string, msg []byte) error {
			ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
			defer cancel()
			conn, err := cfg.dial(ctx, addr)
			if err != nil {
				return fmt.Errorf("smtp dial: %w", err)
			}
			c, err := smtp.NewClient(conn, cfg.SMTPHost)
			if err != nil {
				_ = conn.Close()
				return fmt.Errorf("smtp new client: %w", err)
			}
			defer func() { _ = c.Close() }()
			if ok, _ := c.Extension("STARTTLS"); ok {
				if err := c.StartTLS(&tls.Config{ServerName: cfg.SMTPHost}); err != nil {
					return fmt.Errorf("smtp STARTTLS: %w", err)
				}
			}
			if auth != nil {
				if ok, _ := c.Extension("AUTH"); !ok {
					return fmt.Errorf("smtp: server doesn't support AUTH")
				}
				if err := c.Auth(auth); err != nil {
					return fmt.Errorf("smtp auth: %w", err)
				}
			}
			if err := transmit(c, from, to, msg); err != nil {
				return err
			}
			return c.Quit()
		}
	}
}

// transmit sends one message over an open, authenticated session.
func transmit(c *smtp.Client, from string, to []string, msg []byte) error {
	if err := c.Mail(from); err != nil {
		return fmt.Errorf("smtp MAIL: %w", err)
	}
	for _, r := range to {
		if err := c.Rcpt(r); err != nil {
			return fmt.Errorf("smtp RCPT %s: %w", r, err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("smtp DATA: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("smtp write: %w", err)
	}
	return w.Close()
}

// buildAuth returns the smtp.Auth appropriate for the config, or nil when
// no credentials are configured (unauthenticated dev / relay path).
func (a *Adapter) buildAuth() smtp.Auth {
	if a.cfg.Username == "" {
		return nil
	}
	return smtp.PlainAuth("", a.cfg.Username, a.cfg.Password, a.cfg.SMTPHost)
}

func (a *Adapter) addr() string { return a.cfg.SMTPHost + ":" + a.cfg.SMTPPort }
func (a *Adapter) from() string {
	if a.cfg.FromName != "" {
		return fmt.Sprintf("%q <%s>", a.cfg.FromName, a.cfg.FromAddress)
	}
	return a.cfg.FromAddress
}

func (*Adapter) Type() string { return "email" }

// ListContainers returns an empty response — email has no container concept.
// Callers pass ContainerRef.Ref directly as the To: address.
func (*Adapter) ListContainers(_ context.Context, _ contract.ListContainersRequest) (contract.ListContainersResponse, error) {
	return contract.ListContainersResponse{}, nil
}

// OpenThread sends the initial email in a new thread.
// ContainerRef must be non-nil; ContainerRef.Ref is the To: email address.
// The returned ExternalRef.ThreadRef is the generated Message-ID and serves
// as the anchor for all subsequent replies.
func (a *Adapter) OpenThread(ctx context.Context, req discussion.OpenThreadRequest) (contract.ExternalRef, error) {
	if req.ContainerRef == nil || req.ContainerRef.Ref == "" {
		return contract.ExternalRef{}, fmt.Errorf("email adapter: ContainerRef.Ref (To: address) required")
	}
	to := req.ContainerRef.Ref
	msgID := generateMessageID()
	msg := a.composeInitial(to, msgID, req.SpineID, req.Topic, req.Body)
	if err := a.sendMail(a.addr(), a.buildAuth(), a.cfg.FromAddress, []string{to}, msg); err != nil {
		return contract.ExternalRef{}, fmt.Errorf("email send: %w", err)
	}
	return contract.ExternalRef{Adapter: "email", ThreadRef: msgID, MessageRef: msgID}, nil
}

// PostMessage sends a reply in an existing thread.
// ExternalRef.ThreadRef must be the original Message-ID (from OpenThread).
// Metadata.Attributes["to"] must contain the recipient email address.
func (a *Adapter) PostMessage(ctx context.Context, req discussion.PostMessageRequest) (contract.ExternalRef, error) {
	to := metaAttr(req.Metadata, "to")
	if to == "" {
		return contract.ExternalRef{}, fmt.Errorf("email adapter: Metadata.Attributes[\"to\"] required")
	}
	msgID := generateMessageID()
	msg := a.composeReply(to, msgID, req.ExternalRef.ThreadRef, req.SpineID, req.Body)
	if err := a.sendMail(a.addr(), a.buildAuth(), a.cfg.FromAddress, []string{to}, msg); err != nil {
		return contract.ExternalRef{}, fmt.Errorf("email reply: %w", err)
	}
	return contract.ExternalRef{Adapter: "email", ThreadRef: req.ExternalRef.ThreadRef, MessageRef: msgID}, nil
}

// EditMessage is not supported — you cannot unsend or edit an email.
func (*Adapter) EditMessage(_ context.Context, _ discussion.EditMessageRequest) (contract.ExternalRef, error) {
	return contract.ExternalRef{}, discussion.ErrUnsupported
}

// DeleteMessage is not supported — you cannot recall an email.
func (*Adapter) DeleteMessage(_ context.Context, _ discussion.DeleteMessageRequest) error {
	return discussion.ErrUnsupported
}

// ArchiveThread is not supported — email has no archive concept.
func (*Adapter) ArchiveThread(_ context.Context, _ discussion.ArchiveThreadRequest) error {
	return discussion.ErrUnsupported
}

// StartIngress is a no-op. Inbound email is handled by the notifier's IMAP
// poll loop which routes "discussion" dispatches to the gateway.
func (*Adapter) StartIngress(_ context.Context, _ discussion.SpineWriter) error {
	return nil
}

// --- composition helpers ---

func (a *Adapter) composeInitial(to, msgID, spineID, subject, body string) []byte {
	lines := []string{
		"From: " + a.from(),
		"To: " + to,
		"Subject: " + subject,
		"Message-ID: " + msgID,
		"X-Collective-Subject-ID: " + spineID,
		// RFC 3834: suppress auto-replies from well-behaved mail servers.
		"Auto-Submitted: auto-generated",
		"Precedence: bulk",
	}
	if a.cfg.ReplyTo != "" {
		lines = append(lines, "Reply-To: "+a.cfg.ReplyTo)
	}
	lines = append(lines, "", body)
	return []byte(strings.Join(lines, "\r\n"))
}

func (a *Adapter) composeReply(to, msgID, inReplyTo, spineID, body string) []byte {
	lines := []string{
		"From: " + a.from(),
		"To: " + to,
		"Subject: Re: Collective discussion",
		"Message-ID: " + msgID,
		"In-Reply-To: " + inReplyTo,
		"References: " + inReplyTo,
		"X-Collective-Subject-ID: " + spineID,
		"Auto-Submitted: auto-generated",
		"Precedence: bulk",
	}
	if a.cfg.ReplyTo != "" {
		lines = append(lines, "Reply-To: "+a.cfg.ReplyTo)
	}
	lines = append(lines, "", body)
	return []byte(strings.Join(lines, "\r\n"))
}

func generateMessageID() string {
	return fmt.Sprintf("<%d.collective@collective.local>", time.Now().UnixNano())
}

func metaAttr(meta *contract.Metadata, key string) string {
	if meta == nil {
		return ""
	}
	return meta.Attributes[key]
}

// ProbeConnect dials the SMTP server, negotiates TLS (per cfg.Security), and
// attempts AUTH if credentials are configured. Returns nil on success.
// Used by the gateway Test probe (ADR-0102 §5) — no message is sent.
func ProbeConnect(cfg Config) error {
	addr := cfg.SMTPHost + ":" + cfg.SMTPPort
	tlsCfg := &tls.Config{
		ServerName:         cfg.SMTPHost,
		InsecureSkipVerify: cfg.TLSSkipVerify, //nolint:gosec
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	switch cfg.Security {
	case SecurityTLS:
		conn, err := cfg.dialTLS(ctx, addr, tlsCfg)
		if err != nil {
			return fmt.Errorf("SMTP TLS connect failed: %w", err)
		}
		c, err := smtp.NewClient(conn, cfg.SMTPHost)
		if err != nil {
			return fmt.Errorf("SMTP handshake failed: %w", err)
		}
		defer func() { _ = c.Quit() }()
		if cfg.Username != "" {
			if err := c.Auth(smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.SMTPHost)); err != nil {
				return fmt.Errorf("SMTP AUTH failed: %w", err)
			}
		}
		return nil
	default:
		conn, err := cfg.dial(ctx, addr)
		if err != nil {
			return fmt.Errorf("SMTP connect failed: %w", err)
		}
		c, err := smtp.NewClient(conn, cfg.SMTPHost)
		if err != nil {
			return fmt.Errorf("SMTP handshake failed: %w", err)
		}
		defer func() { _ = c.Quit() }()
		if cfg.Security == SecuritySTARTTLS {
			if err := c.StartTLS(tlsCfg); err != nil {
				return fmt.Errorf("STARTTLS failed: %w", err)
			}
		}
		if cfg.Username != "" {
			if err := c.Auth(smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.SMTPHost)); err != nil {
				return fmt.Errorf("SMTP AUTH failed: %w", err)
			}
		}
		return nil
	}
}
