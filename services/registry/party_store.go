// The party resolver's Postgres seam (ADR-0084). The per-kind SQL reads the
// gateway-written projections directly (ADR-0037) over the one shared pool — the
// same DB-seam pattern as the other *_store.go files, and like them it is
// E2E-owned (ADR-0030/0036): chapter 47 drives every kind end to end against real
// rows (party reads, non-party 404, cross-collective scoping). The kind dispatch +
// the contract live in party_resolver.go; only the SQL lives here.
package main

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// pgxPartyResolver is the Postgres-backed partyResolver.
type pgxPartyResolver struct {
	pool *pgxpool.Pool
}

// Parties dispatches by kind. Each branch resolves on the kind's PUBLIC id.
func (r pgxPartyResolver) Parties(ctx context.Context, collectiveID, contextKind, contextID string) ([]string, bool, error) {
	if collectiveID == "" || contextID == "" {
		return nil, false, nil
	}
	switch contextKind {
	case partyKindCollaboration:
		return r.twoParties(ctx, `
			SELECT caller_partner::text, owner_partner::text
			FROM interactions WHERE collective_id=$1 AND outbox_id=$2 AND NOT is_test`, collectiveID, contextID)
	case partyKindReview:
		return r.twoParties(ctx, `
			SELECT asker_partner::text, target_partner::text
			FROM review_threads WHERE collective_id=$1 AND id=$2`, collectiveID, contextID)
	case partyKindConsultancy:
		return r.twoParties(ctx, `
			SELECT provider_partner::text, client_partner::text
			FROM consultancy_engagements WHERE collective_id=$1 AND id=$2`, collectiveID, contextID)
	case partyKindProject:
		return r.projectParties(ctx, collectiveID, contextID)
	case partyKindDiscussion:
		return r.discussionParties(ctx, collectiveID, contextID)
	default:
		return nil, false, nil
	}
}

// IsParty resolves the parties and reports membership. found=false (absent context
// or unknown kind) is a clean "not a party".
func (r pgxPartyResolver) IsParty(ctx context.Context, collectiveID, contextKind, contextID, partnerID string) (bool, error) {
	if partnerID == "" {
		return false, nil
	}
	parties, found, err := r.Parties(ctx, collectiveID, contextKind, contextID)
	if err != nil || !found {
		return false, err
	}
	for _, p := range parties {
		if p == partnerID {
			return true, nil
		}
	}
	return false, nil
}

// twoParties reads a two-human context (ask / review / consultancy) — a single row
// of (partyA, partyB). pgx.ErrNoRows is "no such context" → found=false (the silent
// denial shape), distinct from a real query error.
func (r pgxPartyResolver) twoParties(ctx context.Context, q, collectiveID, contextID string) ([]string, bool, error) {
	var a, b string
	err := r.pool.QueryRow(ctx, q, collectiveID, contextID).Scan(&a, &b)
	if err == pgx.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return []string{a, b}, true, nil
}

// discussionParties returns the discussion's starter plus every distinct partner
// who authored a message in it (ADR-0087). Agent-authored and unmapped-external
// messages confer no party-ness: agents are not parties (ADR-0084 §3) and external
// authors carry no partner identity. Absent discussion → found=false.
func (r pgxPartyResolver) discussionParties(ctx context.Context, collectiveID, discussionID string) ([]string, bool, error) {
	var starter string
	err := r.pool.QueryRow(ctx, `
		SELECT started_by::text FROM discussions
		WHERE collective_id=$1 AND id=$2
	`, collectiveID, discussionID).Scan(&starter)
	if err == pgx.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	rows, err := r.pool.Query(ctx, `
		SELECT DISTINCT author_partner::text
		FROM discussion_messages
		WHERE collective_id=$1 AND discussion_id=$2 AND author_partner IS NOT NULL
	`, collectiveID, discussionID)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []string{starter}
	seen := map[string]bool{starter: true}
	for rows.Next() {
		var pid string
		if err := rows.Scan(&pid); err != nil {
			return nil, false, err
		}
		if !seen[pid] {
			seen[pid] = true
			out = append(out, pid)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	return out, true, nil
}

// projectParties returns every partner assigned a project-scoped role (the project's
// members, ADR-0073). A project with no role assignments resolves to found=false so a
// guard denies rather than admitting a zero-party context.
func (r pgxPartyResolver) projectParties(ctx context.Context, collectiveID, projectID string) ([]string, bool, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT DISTINCT ra.partner_id::text
		FROM role_assignments ra
		JOIN projects p ON p.id = ra.scope_id AND p.collective_id = $1
		WHERE ra.scope_type = 'project' AND ra.scope_id = $2
	`, collectiveID, projectID)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var pid string
		if err := rows.Scan(&pid); err != nil {
			return nil, false, err
		}
		out = append(out, pid)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(out) == 0 {
		return nil, false, nil
	}
	return out, true, nil
}
