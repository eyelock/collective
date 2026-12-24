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

// IdentityAdapter is the identity_links adapter for a binding or delivery
// adapter. Members link a handle under the integration's kind, so both GitHub
// adapters share "github".
func IdentityAdapter(adapter string) string {
	switch adapter {
	case "github-issues", "github-discussions":
		return "github"
	}
	return adapter
}

// ResolvePartnerByChannel looks up an enrolled inbound identity link (ADR-0122).
// Returns "" (no error) when no mapping exists — callers treat that as
// author_status='unmapped'. (channelType is the adapter slug.)
func (r PgxResolver) ResolvePartnerByChannel(ctx context.Context, collectiveID, channelType, address string) (string, error) {
	if address == "" {
		return "", nil
	}
	var partnerID string
	err := r.Pool.QueryRow(ctx, `
		SELECT recipient_id::text FROM identity_links
		WHERE collective_id = $1 AND adapter = $2 AND lower(address) = lower($3)
		  AND recipient_kind = 'partner'
		LIMIT 1
	`, collectiveID, channelType, address).Scan(&partnerID)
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

// ExternalAuthorRef identifies an unmapped external author to resolve at read
// time: the raw handle plus the adapter it arrived through. The adapter is
// derived from the scope's binding, never stored on the message row.
type ExternalAuthorRef struct {
	Adapter string
	Address string
}

// ResolvedAuthor is the member an external handle maps to.
type ResolvedAuthor struct {
	PartnerID string
	Username  string
}

// ResolveExternalAuthors batch-resolves external refs to members for one
// collective in a SINGLE identity_links query — the one place read-time
// external→member resolution lives (ADR-0135). Refs with no mapping are absent
// from the result; callers treat a miss as "still external". Address match is
// case-insensitive. Resolution is keyed (adapter, address), so a member's Slack
// handle never resolves a same-string GitHub handle.
func (r PgxResolver) ResolveExternalAuthors(ctx context.Context, collectiveID string, refs []ExternalAuthorRef) (map[ExternalAuthorRef]ResolvedAuthor, error) {
	out := map[ExternalAuthorRef]ResolvedAuthor{}
	if len(refs) == 0 {
		return out, nil
	}
	// Distinct (adapter, address) tuples for the unnest join.
	seen := map[ExternalAuthorRef]bool{}
	adapters := make([]string, 0, len(refs))
	addresses := make([]string, 0, len(refs))
	for _, ref := range refs {
		if ref.Adapter == "" || ref.Address == "" || seen[ref] {
			continue
		}
		seen[ref] = true
		adapters = append(adapters, ref.Adapter)
		addresses = append(addresses, ref.Address)
	}
	if len(adapters) == 0 {
		return out, nil
	}
	rows, err := r.Pool.Query(ctx, `
		SELECT req.adapter, req.address, il.recipient_id::text, p.username
		FROM unnest($2::text[], $3::text[]) AS req(adapter, address)
		JOIN identity_links il
		  ON il.collective_id = $1 AND il.recipient_kind = 'partner'
		 AND il.adapter = req.adapter
		 AND lower(il.address) = lower(req.address)
		JOIN partners p ON p.id = il.recipient_id
	`, collectiveID, adapters, addresses)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var ref ExternalAuthorRef
		var ra ResolvedAuthor
		if err := rows.Scan(&ref.Adapter, &ref.Address, &ra.PartnerID, &ra.Username); err != nil {
			return nil, err
		}
		out[ref] = ra
	}
	return out, rows.Err()
}
