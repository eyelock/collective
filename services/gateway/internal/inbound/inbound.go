// Package inbound holds the data-access seams for inbound webhook event
// resolution (ADR-0066 Slice E, ADR-0097 inbound reprocessing; extracted
// ADR-0176 Tier 1): the raw-payload archive, and lookups mapping external
// identities to Partners and binding external_refs to spine record ids.
//
// The inboundResolver interface itself stays in spine_writers.go (a Tier 2
// domain not yet extracted) since spine_writers is its primary consumer;
// PgxResolver here satisfies it structurally without either package
// importing the other.
package inbound

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// EventLog is the data-access seam for the raw inbound event archive.
type EventLog interface {
	Record(ctx context.Context, collectiveID, adapterType, deliveryID string, payload []byte) error
}

// PgxEventLog is the Postgres-backed EventLog.
type PgxEventLog struct{ Pool *pgxpool.Pool }

func (s PgxEventLog) Record(ctx context.Context, collectiveID, adapterType, deliveryID string, payload []byte) error {
	var did any
	if deliveryID != "" {
		did = deliveryID
	}
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO inbound_event_log (collective_id, adapter_type, delivery_id, payload)
		VALUES ($1, $2, $3, $4)
	`, collectiveID, adapterType, did, payload)
	return err
}

// PgxResolver implements the gateway's inboundResolver interface
// (spine_writers.go) — lookups for inbound webhook event resolution.
type PgxResolver struct {
	Pool *pgxpool.Pool
}

// IdentityAdapter is the external_identities adapter for a binding or delivery
// adapter. A member holds a handle under the integration's kind, so both GitHub
// adapters share "github".
func IdentityAdapter(adapter string) string {
	switch adapter {
	case "github-issues", "github-discussions":
		return "github"
	}
	return adapter
}

// ResolvePartnerByChannel returns the member who has proven, on the delivery's
// own integration, that the handle is theirs. Letter case is ignored. Returns ""
// (no error) when nobody has, which callers treat as author_status='unmapped'.
func (r PgxResolver) ResolvePartnerByChannel(ctx context.Context, collectiveID, channelType, address string, via Via) (string, error) {
	if address == "" || via.IntegrationID == "" {
		return "", nil
	}
	var partnerID string
	err := r.Pool.QueryRow(ctx, `
		SELECT partner_id::text FROM external_identities
		WHERE collective_id = $1 AND adapter = $2 AND lower(address) = lower($3)
		  AND integration_id = $4::uuid
		  AND proven_at IS NOT NULL AND ended_at IS NULL AND partner_id IS NOT NULL
	`, collectiveID, channelType, address, via.IntegrationID).Scan(&partnerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return partnerID, nil
}

// ResolveDiscussionBindingByExternalRef finds the discussion spine id for
// a binding whose external_ref matches. For Slack, the external_ref of
// the binding is the channel id; an inbound event's ThreadRef is "channel:ts".
// We strip everything from the first ":" onward before matching.
func (r PgxResolver) ResolveDiscussionBindingByExternalRef(ctx context.Context, collectiveID, adapterType, externalRef string, via Via) (string, error) {
	// Strip thread suffix for adapters that bind by container, not thread.
	matchRef := externalRef
	if i := strings.Index(externalRef, ":"); i > 0 {
		matchRef = externalRef[:i]
	}
	var scopeID string
	err := r.Pool.QueryRow(ctx, `
		SELECT scope_id::text FROM discussion_bindings
		WHERE collective_id = $1 AND adapter_type = $2
		  AND (external_ref = $3 OR external_ref = $4)
		  AND scope_type = 'discussion'
		  AND partner_integration_id = $5::uuid
		LIMIT 1
	`, collectiveID, adapterType, externalRef, matchRef, nullable(via.IntegrationID)).Scan(&scopeID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return scopeID, nil
}

// ResolveForumBindingByExternalRef finds the forum a channel is bound to via a
// scope_type='forum' binding — the channel-ingest counterpart to
// ResolveDiscussionBindingByExternalRef (ADR-0114). A forum binding's
// external_ref is the bare channel (Slack channel id, etc.); an inbound event's
// ThreadRef is "channel:ts", so we strip the ":ts" suffix before matching.
// partner_integration_id is returned so the materialised anchor inherits the
// forum's integration instance. Returns ("", nil, nil) when the channel is
// bound to no forum.
func (r PgxResolver) ResolveForumBindingByExternalRef(ctx context.Context, collectiveID, adapterType, externalRef string, via Via) (string, *string, error) {
	matchRef := externalRef
	if i := strings.Index(externalRef, ":"); i > 0 {
		matchRef = externalRef[:i]
	}
	var forumID string
	var partnerIntegrationID *string
	err := r.Pool.QueryRow(ctx, `
		SELECT scope_id::text, partner_integration_id::text FROM discussion_bindings
		WHERE collective_id = $1 AND adapter_type = $2 AND external_ref = $3
		  AND scope_type = 'forum'
		  AND partner_integration_id = $4::uuid
		LIMIT 1
	`, collectiveID, adapterType, matchRef, nullable(via.IntegrationID)).Scan(&forumID, &partnerIntegrationID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	return forumID, partnerIntegrationID, nil
}

// ResolveTaskBindingByExternalRef finds the ticket id for a task binding.
// For GitHub the external_ref is "owner/repo/number".
func (r PgxResolver) ResolveTaskBindingByExternalRef(ctx context.Context, collectiveID, adapterType, externalRef string, via Via) (string, error) {
	var ticketID string
	err := r.Pool.QueryRow(ctx, `
		SELECT ticket_id::text FROM task_bindings
		WHERE collective_id = $1 AND adapter_type = $2 AND external_ref = $3
		  AND partner_integration_id = $4::uuid
		LIMIT 1
	`, collectiveID, adapterType, externalRef, nullable(via.IntegrationID)).Scan(&ticketID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return ticketID, nil
}

// nullable maps "" to SQL NULL, which no binding's integration equals.
func nullable(id string) any {
	if id == "" {
		return nil
	}
	return id
}

// --- read-time external author resolution (ADR-0135) ---

// ExternalAuthorRef identifies one stored row's unmapped external author: the
// raw handle, the integration the row arrived through and when it was stored.
type ExternalAuthorRef struct {
	IntegrationID string
	Address       string
	At            time.Time
}

// ResolvedAuthor is the member an external handle maps to.
type ResolvedAuthor struct {
	PartnerID string
	Username  string
}

// ResolveExternalAuthors batch-resolves external refs to members for one
// collective in a SINGLE query — the one place read-time external→member
// resolution lives (ADR-0135). A ref is answered by the proofs of its handle
// made on its own integration, letter case ignored: the earliest one that had
// not ended when the row was stored, of those with no move of the integration
// between the row and the proof. So a row stored before its author's proof is
// theirs unless the integration was pointed elsewhere in between, and a later
// holder never takes an earlier holder's rows. Refs with no answer, and every ref naming no integration, are absent from the result;
// callers treat a miss as "still external".
func (r PgxResolver) ResolveExternalAuthors(ctx context.Context, collectiveID string, refs []ExternalAuthorRef) (map[ExternalAuthorRef]ResolvedAuthor, error) {
	out := map[ExternalAuthorRef]ResolvedAuthor{}
	seen := map[ExternalAuthorRef]bool{}
	asked := make([]ExternalAuthorRef, 0, len(refs))
	integrations := make([]string, 0, len(refs))
	addresses := make([]string, 0, len(refs))
	times := make([]time.Time, 0, len(refs))
	for _, ref := range refs {
		if ref.IntegrationID == "" || ref.Address == "" || seen[ref] {
			continue
		}
		seen[ref] = true
		asked = append(asked, ref)
		integrations = append(integrations, ref.IntegrationID)
		addresses = append(addresses, ref.Address)
		times = append(times, ref.At)
	}
	if len(asked) == 0 {
		return out, nil
	}
	// The join to partners comes after the pick, so a proof that now names
	// nobody answers "nobody" rather than passing the row to a later holder.
	rows, err := r.Pool.Query(ctx, `
		SELECT req.n, held.partner_id::text, p.username
		FROM unnest($2::uuid[], $3::text[], $4::timestamptz[]) WITH ORDINALITY AS req(integration_id, address, at, n)
		CROSS JOIN LATERAL (
			SELECT partner_id FROM external_identities e
			WHERE collective_id = $1 AND integration_id = req.integration_id
			  AND lower(address) = lower(req.address)
			  AND proven_at IS NOT NULL AND (ended_at IS NULL OR ended_at > req.at)
			  AND NOT EXISTS (
				SELECT 1 FROM integration_moves m
				WHERE m.collective_id = $1 AND m.integration_id = e.integration_id
				  AND m.moved_at > req.at AND m.moved_at <= e.proven_at)
			ORDER BY proven_at, id
			LIMIT 1
		) held
		JOIN partners p ON p.id = held.partner_id
	`, collectiveID, integrations, addresses, times)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var n int
		var ra ResolvedAuthor
		if err := rows.Scan(&n, &ra.PartnerID, &ra.Username); err != nil {
			return nil, err
		}
		out[asked[n-1]] = ra
	}
	return out, rows.Err()
}
