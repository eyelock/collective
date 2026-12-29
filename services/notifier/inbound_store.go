package main

import (
	"context"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// inboundStore is the data-access seam for the inbound pipeline (ADR-0030).
// processInbound depends on this interface, not on *pgxpool.Pool directly, so
// its orchestration/decision logic can be unit-tested with a fake — no live
// Postgres. pgxInboundStore is the production implementation; the SQL lives
// here, the decisions live in processInbound.
type inboundStore interface {
	// ClaimInbound dedupes via INSERT ... ON CONFLICT DO NOTHING. Returns true
	// only if this call won the race (the row didn't already exist).
	ClaimInbound(ctx context.Context, msg inboundMessage) (bool, error)

	// LookupSender resolves a channel address a member of the given collective has
	// proven is theirs to that member and collective. A non-nil error means "not
	// enrolled / not found", which a deactivated member's address is too.
	LookupSender(ctx context.Context, source, from, inCollective string) (partnerID, collectiveID string, err error)

	// LookupSubjectKind reports whether subjectID names a "review" thread, a
	// "question", a "discussion", or is "unknown" within the given collective.
	LookupSubjectKind(ctx context.Context, subjectID, collectiveID string) (string, error)

	// FinalizeInbound records the resolved status/reason/attribution on the
	// audit row. Returns (status, reason) so callers can return in one line;
	// ("error", why) when the row could not be updated.
	FinalizeInbound(ctx context.Context, msg inboundMessage, status, reason, sender, collective string) (string, string)
}

// pgxInboundStore is the Postgres-backed inboundStore. The SQL here is moved
// from the former inline queries in processInbound/claimInbound/
// finalizeInbound.
type pgxInboundStore struct {
	pool   *pgxpool.Pool
	logger *slog.Logger
}

func (s pgxInboundStore) ClaimInbound(ctx context.Context, msg inboundMessage) (bool, error) {
	// Until FinalizeInbound says otherwise, the message was not dealt with.
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO inbound_messages (external_id, source, status, rejection_reason)
		VALUES ($1, $2, 'error', 'outcome not recorded')
		ON CONFLICT (external_id) DO NOTHING
	`, msg.ExternalID, msg.Source)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

func (s pgxInboundStore) LookupSender(ctx context.Context, source, from, inCollective string) (string, string, error) {
	// Inbound attribution reads proven handles, not delivery routes — "recognise
	// me as this", separate from "reach me there". An address counts once a
	// member has proven it is theirs, letter case ignored, and one member holds
	// it in a collective. A deactivated member creates no new content (ADR-0144),
	// so their proof does not match. It is kept: reactivation restores it. Only
	// the collective whose mailbox received the message is searched.
	var partnerID, collectiveID string
	err := s.pool.QueryRow(ctx, `
		SELECT e.partner_id::text, e.collective_id::text
		FROM external_identities e
		JOIN partners p ON p.id = e.partner_id AND p.deactivated_at IS NULL
		WHERE e.adapter = $1 AND lower(e.address) = lower($2) AND e.collective_id = $3::uuid
		  AND e.proven_at IS NOT NULL AND e.ended_at IS NULL
		ORDER BY e.proven_at, e.id
		LIMIT 1
	`, source, from, inCollective).Scan(&partnerID, &collectiveID)
	if err != nil {
		return "", "", err
	}
	return partnerID, collectiveID, nil
}

func (s pgxInboundStore) LookupSubjectKind(ctx context.Context, subjectID, collectiveID string) (string, error) {
	var kind string
	err := s.pool.QueryRow(ctx, `
		SELECT CASE
		  WHEN EXISTS(SELECT 1 FROM review_threads WHERE id = $1 AND collective_id = $2) THEN 'review'
		  WHEN EXISTS(SELECT 1 FROM questions WHERE id = $1 AND collective_id = $2) THEN 'question'
		  WHEN EXISTS(SELECT 1 FROM discussions WHERE id = $1 AND collective_id = $2) THEN 'discussion'
		  ELSE 'unknown'
		END
	`, subjectID, collectiveID).Scan(&kind)
	return kind, err
}

func (s pgxInboundStore) FinalizeInbound(ctx context.Context, msg inboundMessage, status, reason, sender, collective string) (string, string) {
	// subject_id is a uuid column, and the value comes from a mail header.
	var subject string
	if id, err := uuid.Parse(msg.SubjectID); err == nil {
		subject = id.String()
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE inbound_messages
		SET status = $1,
		    rejection_reason = NULLIF($2, ''),
		    sender_partner = NULLIF($3, '')::uuid,
		    collective_id  = NULLIF($4, '')::uuid,
		    subject_id     = NULLIF($5, '')::uuid,
		    processed_at = now()
		WHERE external_id = $6
	`, status, reason, sender, collective, subject, msg.ExternalID)
	if err != nil {
		s.logger.Error("inbound outcome not recorded", "external_id", msg.ExternalID, "status", status, "reason", reason, "err", err)
		return "error", "outcome not recorded: " + err.Error()
	}
	return status, reason
}

// inboundEnv reads the gateway URL from env.
func inboundEnv() string {
	return getenv("GATEWAY_URL", "http://localhost:7100")
}
