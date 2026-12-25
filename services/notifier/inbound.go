// inbound.go — inbound channel processing pipeline (ADR-0102 §4).
//
// Closes the conversations-not-silos loop: a Partner replies to a
// Collective email, the reply lands back in the original review thread
// or question. Cross-channel continuity via the notification's Reply-To
// address, or the X-Collective-Subject-ID header (both added on outbound).
//
// Transport: IMAP poll via drainIMAPInbound (inbound_imap.go). The
// pipeline is decoupled from the transport — processInbound() takes a
// parsed message, not raw SMTP.
//
// Loop prevention: when an inbound message produces a notification, the
// notifier's fan-out suppresses the sender's own channels for that
// notification only (the responder already knows; emailing them back
// would risk an auto-reply loop).
//
// DB-backed store functions live in inbound_store.go (ADR-0030).
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/auth"
)

// internalDispatchAudience is the call-token aud for the gateway's inbound-dispatch hop.
// Must match the constant in services/gateway/internal_dispatch.go.
const internalDispatchAudience = "collective:internal/dispatch"

// inboundMessage is the shape we extract from any inbound transport.
// Decoupled from any transport-specific JSON.
type inboundMessage struct {
	ExternalID string // Message-ID for email, ts for Slack
	Source     string // "email" | "slack"
	From       string // sender email address (or Slack user)
	SubjectID  string // value of X-Collective-Subject-ID
	ReplyToken string // value of X-Collective-Reply-Token
	// ToTags and CcTags are the reply address tags an email was sent to; a mail
	// app's reply carries its thread and token there, not in the two headers.
	ToTags, CcTags []string
	Automatic      bool   // a program sent it (RFC 3834 Auto-Submitted)
	Raw            []byte // the whole message, for the email signature check
	Body           string // already-stripped reply text (no quoted history)
	// RFC 2822 threading headers — populated by the IMAP poll path (ADR-0102 §4).
	// Empty for Slack (future) and other transports without threading headers.
	InReplyTo  string // In-Reply-To header
	References string // first References entry
	RawHeaders string // full header block — archived to inbound_event_log
}

func firstHeader(h map[string][]string, names ...string) string {
	for _, n := range names {
		if v, ok := h[n]; ok && len(v) > 0 {
			return strings.TrimSpace(v[0])
		}
	}
	return ""
}

// stripQuoted removes common email reply artefacts (quoted history,
// signature dividers) so only the reply's new text remains.
func stripQuoted(body string) string {
	lines := strings.Split(body, "\r\n")
	if len(lines) == 1 {
		lines = strings.Split(body, "\n")
	}
	out := make([]string, 0, len(lines))
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		// "On ... wrote:" attribution line ends the new reply
		if strings.HasPrefix(trim, "On ") && strings.HasSuffix(trim, "wrote:") {
			break
		}
		// Outlook quotes under a header block, with no ">"
		if quoteHeaderBlock(lines[i:]) {
			// and may rule it off with underscores.
			for len(out) > 0 && strings.Trim(out[len(out)-1], "_ \t\r") == "" {
				out = out[:len(out)-1]
			}
			break
		}
		// "-- " signature divider (RFC 3676)
		if trim == "--" || trim == "-- " {
			break
		}
		// Quoted block
		if strings.HasPrefix(line, ">") {
			break
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// quoteHeaderBlock reports whether lines open with the header block a mail app
// puts above the message it quotes: From:, then more header fields among which
// are the date and the subject. A "From:" the member wrote is not one.
func quoteHeaderBlock(lines []string) bool {
	var dated, subject bool
	for i, line := range lines {
		name, _, ok := strings.Cut(strings.TrimSpace(line), ":")
		name = strings.ToLower(strings.Trim(name, "*"))
		if i == 0 {
			if !ok || name != "from" {
				return false
			}
			continue
		}
		switch {
		case ok && (name == "sent" || name == "date"):
			dated = true
		case ok && name == "subject":
			subject = true
		case ok && (name == "to" || name == "cc" || name == "importance"):
		default:
			return dated && subject
		}
	}
	return dated && subject
}

// withoutReplyToken drops the reply token from a header block, folded lines
// included, so the archived headers do not carry it.
func withoutReplyToken(headers string) string {
	var out []string
	dropping := false
	for _, line := range strings.SplitAfter(headers, "\n") {
		if line != "" && line[0] != ' ' && line[0] != '\t' {
			name, _, _ := strings.Cut(line, ":")
			dropping = strings.EqualFold(strings.TrimSpace(name), "X-Collective-Reply-Token")
		}
		if !dropping {
			out = append(out, line)
		}
	}
	return strings.Join(out, "")
}

// replyTag picks the reply address tag a message was sent to, with the thread it
// names. The tag is "" when To holds none; several reports that To and Cc hold
// more than one between them.
func replyTag(to, cc []string) (tag, thread string, several bool) {
	found := map[string]string{} // tag, in lower case, to thread
	for _, t := range append(append([]string{}, to...), cc...) {
		if id, ok := auth.ReplyTagThread(t); ok {
			found[strings.ToLower(t)] = id
		}
	}
	if len(found) > 1 {
		return "", "", true
	}
	for _, t := range to {
		if id, ok := found[strings.ToLower(t)]; ok {
			return strings.ToLower(t), id, false
		}
	}
	return "", "", false
}

// processInbound runs the dedupe + auth + routing pipeline for one
// inbound message. Transport-agnostic — IMAP poll and future webhook
// handlers both call this.
//
// signer mints a per-request call-token for the gateway hop (ADR-0071).
// COLLECTIVE_SIGNING_KEY_PEM is required; startup fails if unset.
//
// Returns (status, reason) for the inbound_messages row.
func processInbound(ctx context.Context, logger *slog.Logger, store inboundStore, msg inboundMessage, gatewayURL string, signer *auth.Signer, mailbox inboundMailbox) (string, string) {
	// 1. Dedupe — INSERT ON CONFLICT NOTHING. If we don't claim it, skip silently.
	claimed, err := store.ClaimInbound(ctx, msg)
	if err != nil {
		logger.Error("inbound claim failed", "external_id", msg.ExternalID, "err", err)
		return "error", "claim failed: " + err.Error()
	}
	if !claimed {
		return "duplicate", "already processed"
	}

	// 2. The thread is named by the reply address a mail app sent to, or by the
	// subject header of a message that carries its token in a header.
	var tag string
	if msg.Source == "email" && msg.ReplyToken == "" {
		found, thread, several := replyTag(msg.ToTags, msg.CcTags)
		switch {
		case several:
			return store.FinalizeInbound(ctx, msg, "rejected", "more than one reply address", "", mailbox.CollectiveID)
		case found == "":
		case msg.SubjectID != "" && !strings.EqualFold(msg.SubjectID, thread):
			return store.FinalizeInbound(ctx, msg, "rejected", "reply address and X-Collective-Subject-ID name different threads", "", mailbox.CollectiveID)
		default:
			tag, msg.SubjectID = found, thread
		}
		// An out-of-office answer to a notification is not the member writing.
		if tag != "" && msg.Automatic {
			return store.FinalizeInbound(ctx, msg, "rejected", "automatic reply", "", mailbox.CollectiveID)
		}
	}
	if msg.SubjectID == "" {
		return store.FinalizeInbound(ctx, msg, "rejected", "missing X-Collective-Subject-ID header or reply address", "", "")
	}

	// 3. Look up the sender among the members of the mailbox's collective.
	senderPartner, collectiveID, err := store.LookupSender(ctx, msg.Source, msg.From, mailbox.CollectiveID)
	if err != nil {
		return store.FinalizeInbound(ctx, msg, "rejected", "sender not enrolled: "+auth.RedactReplyTags(msg.From), "", mailbox.CollectiveID)
	}

	if signer == nil {
		logger.Error("inbound dispatch misconfigured — signer is nil (COLLECTIVE_SIGNING_KEY_PEM required)",
			"external_id", msg.ExternalID)
		return store.FinalizeInbound(ctx, msg, "error", "dispatch error: call-token signer not configured", senderPartner, collectiveID)
	}

	// 4. The reply carries the token sent to this member about this thread.
	verified := false
	switch {
	case msg.Source != "email":
		verified = true
	case tag != "":
		verified = signer.VerifyReplyTag(tag, collectiveID, senderPartner)
	default:
		verified = signer.VerifyReplyToken(msg.ReplyToken, collectiveID, senderPartner, msg.SubjectID)
	}
	if !verified {
		return store.FinalizeInbound(ctx, msg, "rejected", "missing or invalid reply token", senderPartner, collectiveID)
	}

	// 5. An email is attributed to its From address once that address's domain
	// has signed the message. It comes after the token, so only a token holder
	// can cause DNS lookups.
	if msg.Source == "email" {
		var byAddress string
		if tag != "" {
			byAddress = msg.SubjectID
		}
		if err := verifySenderDomain(ctx, msg.Raw, msg.From, mailbox.LookupTXT, byAddress); err != nil {
			return store.FinalizeInbound(ctx, msg, "rejected", "sender not verified: "+err.Error(), "", mailbox.CollectiveID)
		}
	}

	// 6. Identify whether subject_id is a review thread, a question or a discussion.
	kind, err := store.LookupSubjectKind(ctx, msg.SubjectID, collectiveID)
	if err != nil || kind == "unknown" {
		return store.FinalizeInbound(ctx, msg, "rejected", "subject_id not found in this collective", senderPartner, collectiveID)
	}

	// The member's token is not posted or archived with what they wrote.
	if tag != "" {
		own := regexp.MustCompile("(?i)" + regexp.QuoteMeta(tag))
		msg.Body = own.ReplaceAllString(msg.Body, "redacted")
		msg.RawHeaders = own.ReplaceAllString(msg.RawHeaders, "redacted")
	}
	msg.Body = auth.RedactReplyTags(msg.Body)

	// 7. Route into the gateway's internal-dispatch endpoint (ADR-0071).
	if err := routeInbound(ctx, gatewayURL, collectiveID, kind, msg, senderPartner, signer); err != nil {
		logger.Error("inbound dispatch failed", "external_id", msg.ExternalID, "kind", kind, "err", err)
		return store.FinalizeInbound(ctx, msg, "error", "dispatch failed: "+err.Error(), senderPartner, collectiveID)
	}
	logger.Info("inbound dispatched", "external_id", msg.ExternalID, "kind", kind, "sender", senderPartner, "subject_id", msg.SubjectID)
	return store.FinalizeInbound(ctx, msg, "processed", "dispatched", senderPartner, collectiveID)
}

// routeInbound POSTs the verified inbound reply to the gateway's
// internal-dispatch endpoint (ADR-0071). Mints a short-lived call-token
// asserting the verified sender; the gateway verifies signature + issuer +
// audience against the collective JWKS.
func routeInbound(ctx context.Context, gatewayURL, collectiveID, kind string, msg inboundMessage, senderPartner string, signer *auth.Signer) error {
	switch kind {
	case "review", "question", "discussion":
		// supported
	default:
		return fmt.Errorf("unknown kind: %s", kind)
	}

	tok, err := signer.Mint(auth.CallTokenClaims{
		RequestID:       uuid.New().String(),
		CollectiveID:    collectiveID,
		CallerPartnerID: senderPartner,
		EngagementLevel: kind,
	}, internalDispatchAudience, 0)
	if err != nil {
		return fmt.Errorf("mint call-token: %w", err)
	}
	authHeader := "Bearer " + tok

	payload := map[string]any{
		"collective_id":  collectiveID,
		"caller_partner": senderPartner,
		"kind":           kind,
		"subject_id":     msg.SubjectID,
		"text":           msg.Body,
	}
	if msg.ExternalID != "" && msg.InReplyTo != "" {
		payload["provenance"] = map[string]string{
			"external_message_id":  msg.ExternalID,
			"external_parent_id":   msg.InReplyTo,
			"external_message_ref": msg.References,
			"adapter_type":         msg.Source,
			"raw_payload":          auth.RedactReplyTags(withoutReplyToken(msg.RawHeaders)),
		}
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(gatewayURL, "/")+"/v1/internal/dispatch", strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("X-Collective-Inbound-Sender", senderPartner)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		respBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("gateway %d: %s", resp.StatusCode, string(respBody))
	}
	return nil
}
