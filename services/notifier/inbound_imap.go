// inbound_imap.go — IMAP poll inbound for email-instance integrations (ADR-0102 §4).
// Processes unseen messages from the collective's designated notification sender
// (inbound_mode=imap_poll) through the transport-agnostic processInbound pipeline.
package main

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	emailadapter "github.com/eyelock/collective/adapters/email"
	"github.com/eyelock/collective/libs/auth"
)

// drainIMAPInbound polls the IMAP mailbox for the given email config, processes
// each unseen message through the processInbound pipeline, and returns the number
// of messages processed.
// Returns (0, nil) when IMAP is not configured (InboundMode != "imap_poll").
func drainIMAPInbound(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool, cfg emailadapter.Config, gatewayURL string, signer *auth.Signer, mailbox inboundMailbox) (int, error) {
	msgs, err := emailadapter.PollIMAP(ctx, cfg)
	if err != nil {
		return 0, err
	}
	processed := 0
	store := pgxInboundStore{pool: pool, logger: logger}
	for _, m := range msgs {
		im := inboundMessage{
			ExternalID: "email:" + m.MessageID,
			Source:     "email",
			From:       m.From,
			SubjectID:  m.SubjectID,
			ReplyToken: m.ReplyToken,
			ToTags:     m.ToTags,
			CcTags:     m.CcTags,
			Automatic:  m.Automatic,
			Raw:        m.Raw,
			Body:       m.Body,
			InReplyTo:  m.InReplyTo,
			References: m.References,
			RawHeaders: m.RawHeaders,
		}
		status, reason := processInbound(ctx, logger, store, im, gatewayURL, signer, mailbox)
		if status == "duplicate" {
			continue
		}
		processed++
		logger.Info("imap inbound processed", "external_id", im.ExternalID, "status", status, "reason", reason)
	}
	return processed, nil
}
