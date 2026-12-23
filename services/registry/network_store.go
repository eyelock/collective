package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// networkEdge is the internal shape of a network_membership row — enough to do
// the permission check (workspace_id) and the state-machine guards (tier,
// status) without re-querying.
type networkEdge struct {
	ID           string
	CollectiveID string
	WorkspaceID  string
	IntroducerID string
	MemberID     string
	Tier         string
	Status       string
}

// networkEntry is the list view of one curated-network member (FR6) — the
// member's identity + the edge metadata + their self-maintained availability
// (FR8) so a Partner sees who is around to work.
type networkEntry struct {
	EdgeID            string `json:"edge_id"`
	MemberPartnerID   string `json:"member_partner_id"`
	MemberUsername    string `json:"member_username"`
	MemberDisplayName string `json:"member_display_name"`
	Tier              string `json:"tier"`
	Annotation        string `json:"annotation"`
	Availability      string `json:"availability"`
	Status            string `json:"status"`
	CreatedAt         string `json:"created_at"`
	// DeactivatedAt is non-nil when the member side of this edge is frozen
	// (ADR-0144). This is the introducer's own durable relationship record,
	// not a discovery surface — the edge is never hidden from them, only
	// shown as frozen (no new action possible; the member can't log in).
	DeactivatedAt *time.Time `json:"deactivated_at,omitempty"`
}

// introducerView is the "who brought me on board" answer for the Associate's
// own landing view (ADR-0077 §5) — the introducing Partner's identity + since-
// when, resolved from the inbound edge.
type introducerView struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Since       string `json:"since"`
}

// networkStore is the data-access seam (ADR-0030) for the durable Associate
// edge (ADR-0077). Handlers depend on this interface, not *pgxpool.Pool, so
// their validation/guard branches are unit-testable with a fake.
type networkStore interface {
	// WorkspaceOwner resolves the workspace's owning Partner — the "introducing
	// Partner" recorded on every edge (so attribution lands on the Partner, not
	// a co_admin who happens to add the member; ADR-0046).
	WorkspaceOwner(ctx context.Context, workspaceID string) (string, error)
	// OwnerWorkspace resolves a Partner's own workspace id — the scope for the
	// network:manage check on a card-/edge-addressed mutation (ADR-0017: one
	// workspace per Partner).
	OwnerWorkspace(ctx context.Context, partnerID string) (string, error)
	// ListNetwork pages the introducer's Associate edges (#600, ADR-0139):
	// callers pass limit+1 rows so the handler can detect a next page.
	ListNetwork(ctx context.Context, introducerID string, limit, offset int) ([]networkEntry, error)
	// CountNetwork is X-Total-Count for ListNetwork — a plain
	// introducer-scoped COUNT(*), genuinely cheap.
	CountNetwork(ctx context.Context, introducerID string) (int, error)
	// IntroducerOf resolves the active Associate edge where the caller is the
	// MEMBER (not the introducer) — i.e. "who brought me on board" — for the
	// Associate's own read-only landing view (ADR-0077 §5). Returns pgx.ErrNoRows
	// when the caller has no active inbound edge (a full Partner, or removed).
	IntroducerOf(ctx context.Context, memberID string) (introducerView, error)
	EdgeByID(ctx context.Context, collectiveID, edgeID string) (networkEdge, error)
	// EdgeByMember loads the introducer→member edge — the nomination guard checks
	// the nominee is an active Associate before nominating them (FR63).
	EdgeByMember(ctx context.Context, collectiveID, introducerID, memberID string) (networkEdge, error)
	AnnotateEdge(ctx context.Context, edgeID, annotation string) (int64, error)

	// RemoveAssociate drops the durable edge and cascade-revokes, in one
	// transaction (ADR-0077): every live project_shares ACL whose subject is the
	// associate AND whose granting project belongs to the introducer's workspace
	// owner, plus the associate's memberships in the introducer's projects. Each
	// ACL revoke writes an ADR-0019 audit row; the edge is set status='removed';
	// associate.removed is emitted. The partners row stays for history.
	RemoveAssociate(ctx context.Context, collectiveID, edgeID, changedBy string) (revokedShares int, err error)
}

type pgxNetworkStore struct {
	pool *pgxpool.Pool
}

func (s pgxNetworkStore) WorkspaceOwner(ctx context.Context, workspaceID string) (string, error) {
	var owner string
	err := s.pool.QueryRow(ctx, `
		SELECT ra.partner_id::text
		FROM role_assignments ra
		WHERE ra.scope_type = 'workspace' AND ra.scope_id = $1
		  AND ra.role_id = (SELECT id FROM roles WHERE slug = 'workspace.owner' AND collective_id IS NULL)
		LIMIT 1
	`, workspaceID).Scan(&owner)
	return owner, err
}

func (s pgxNetworkStore) OwnerWorkspace(ctx context.Context, partnerID string) (string, error) {
	var wsID string
	err := s.pool.QueryRow(ctx, `
		SELECT ra.scope_id::text
		FROM role_assignments ra
		WHERE ra.scope_type = 'workspace' AND ra.partner_id = $1
		  AND ra.role_id = (SELECT id FROM roles WHERE slug = 'workspace.owner' AND collective_id IS NULL)
		LIMIT 1
	`, partnerID).Scan(&wsID)
	return wsID, err
}

// ListNetwork returns the introducer's Associate edges. Deactivated members
// are NOT filtered out here (ADR-0144): this is the introducer's own durable
// relationship roster, not a public discovery surface, so a frozen member's
// edge stays visible — DeactivatedAt lets the caller render it as stalled
// (no new action possible) instead of silently vanishing.
func (s pgxNetworkStore) ListNetwork(ctx context.Context, introducerID string, limit, offset int) ([]networkEntry, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT nm.id::text, p.id::text, p.username, p.display_name, nm.tier,
		       COALESCE(nm.annotation, ''), COALESCE(cp.availability, 'unavailable'),
		       nm.status, nm.created_at, p.deactivated_at
		FROM network_membership nm
		JOIN partners p ON p.id = nm.member_partner_id
		LEFT JOIN contractor_profiles cp ON cp.partner_id = nm.member_partner_id
		WHERE nm.introducer_partner_id = $1 AND nm.status = 'active'
		ORDER BY nm.tier, p.username, nm.id
		LIMIT $2 OFFSET $3
	`, introducerID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []networkEntry{}
	for rows.Next() {
		var e networkEntry
		var createdAt time.Time
		if err := rows.Scan(&e.EdgeID, &e.MemberPartnerID, &e.MemberUsername, &e.MemberDisplayName,
			&e.Tier, &e.Annotation, &e.Availability, &e.Status, &createdAt, &e.DeactivatedAt); err != nil {
			return nil, err
		}
		e.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s pgxNetworkStore) CountNetwork(ctx context.Context, introducerID string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM network_membership WHERE introducer_partner_id = $1 AND status = 'active'`,
		introducerID).Scan(&n)
	return n, err
}

func (s pgxNetworkStore) IntroducerOf(ctx context.Context, memberID string) (introducerView, error) {
	var v introducerView
	var since time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT p.username, p.display_name, nm.created_at
		FROM network_membership nm
		JOIN partners p ON p.id = nm.introducer_partner_id
		WHERE nm.member_partner_id = $1 AND nm.status = 'active'
		ORDER BY nm.created_at
		LIMIT 1
	`, memberID).Scan(&v.Username, &v.DisplayName, &since)
	if err != nil {
		return introducerView{}, err
	}
	v.Since = since.UTC().Format(time.RFC3339)
	return v, nil
}

func (s pgxNetworkStore) EdgeByID(ctx context.Context, collectiveID, edgeID string) (networkEdge, error) {
	var e networkEdge
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, collective_id::text, workspace_id::text,
		       introducer_partner_id::text, member_partner_id::text, tier, status
		FROM network_membership WHERE collective_id = $1 AND id = $2
	`, collectiveID, edgeID).Scan(&e.ID, &e.CollectiveID, &e.WorkspaceID, &e.IntroducerID, &e.MemberID, &e.Tier, &e.Status)
	return e, err
}

func (s pgxNetworkStore) EdgeByMember(ctx context.Context, collectiveID, introducerID, memberID string) (networkEdge, error) {
	var e networkEdge
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, collective_id::text, workspace_id::text,
		       introducer_partner_id::text, member_partner_id::text, tier, status
		FROM network_membership
		WHERE collective_id = $1 AND introducer_partner_id = $2 AND member_partner_id = $3
	`, collectiveID, introducerID, memberID).Scan(&e.ID, &e.CollectiveID, &e.WorkspaceID, &e.IntroducerID, &e.MemberID, &e.Tier, &e.Status)
	return e, err
}

func (s pgxNetworkStore) AnnotateEdge(ctx context.Context, edgeID, annotation string) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE network_membership SET annotation = NULLIF($2,''), updated_at = now() WHERE id = $1
	`, edgeID, annotation)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// projectShare is a (project_id, agent_id, subject) row to revoke during an
// associate-removal or project-close cascade.
type projectShare struct {
	projectID, agentID, subject string
}

func (s pgxNetworkStore) RemoveAssociate(ctx context.Context, collectiveID, edgeID, changedBy string) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Who is the associate, and who introduced them?
	var introducer, member string
	if err := tx.QueryRow(ctx, `
		SELECT introducer_partner_id::text, member_partner_id::text
		FROM network_membership WHERE collective_id=$1 AND id=$2 FOR UPDATE
	`, collectiveID, edgeID).Scan(&introducer, &member); err != nil {
		return 0, err
	}
	subject := "partner:" + member

	// Live project_shares the associate holds where the granting project belongs
	// to the introducer's workspace owner (i.e. shares the introducer made).
	shares, err := loadIntroducerShares(ctx, tx, collectiveID, subject, introducer)
	if err != nil {
		return 0, err
	}
	if err := revokeShares(ctx, tx, collectiveID, shares, changedBy, "associate "+member+" removed"); err != nil {
		return 0, err
	}

	// Drop the associate's project memberships in the introducer's projects.
	if _, err := tx.Exec(ctx, `
		DELETE FROM role_assignments ra
		USING projects pr
		WHERE ra.scope_type='project' AND ra.scope_id = pr.id
		  AND ra.partner_id = $1 AND pr.created_by_partner = $2 AND pr.collective_id = $3
	`, member, introducer, collectiveID); err != nil {
		return 0, err
	}

	// Drop the edge (partners row stays for history/attribution).
	if _, err := tx.Exec(ctx,
		`UPDATE network_membership SET status='removed', updated_at=now() WHERE id=$1`, edgeID); err != nil {
		return 0, err
	}
	if err := emitOutbox(ctx, tx, collectiveID, "associate.removed", map[string]any{
		"edge_id": edgeID, "introducer_partner_id": introducer, "member_partner_id": member,
		"revoked_shares": len(shares),
	}); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return len(shares), nil
}

// loadIntroducerShares finds the live project_shares for a subject whose
// granting project was created by the introducing Partner — the shares the
// introducer is responsible for and may revoke on removal.
func loadIntroducerShares(ctx context.Context, tx pgx.Tx, collectiveID, subject, introducer string) ([]projectShare, error) {
	rows, err := tx.Query(ctx, `
		SELECT ps.project_id::text, ps.agent_id::text, ps.subject
		FROM project_shares ps
		JOIN projects pr ON pr.id = ps.project_id
		WHERE ps.collective_id=$1 AND ps.subject=$2 AND pr.created_by_partner=$3
	`, collectiveID, subject, introducer)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []projectShare
	for rows.Next() {
		var sh projectShare
		if err := rows.Scan(&sh.projectID, &sh.agentID, &sh.subject); err != nil {
			return nil, err
		}
		out = append(out, sh)
	}
	return out, rows.Err()
}

// revokeShares deletes each share's agent_acls row (audited, ADR-0019) and the
// project_shares mirror, in the given transaction.
func revokeShares(ctx context.Context, tx pgx.Tx, collectiveID string, shares []projectShare, changedBy, reason string) error {
	for _, sh := range shares {
		before, err := loadACLSnapshot(ctx, tx, collectiveID, sh.agentID)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`DELETE FROM agent_acls WHERE collective_id=$1 AND agent_id=$2 AND subject=$3`,
			collectiveID, sh.agentID, sh.subject); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`DELETE FROM project_shares WHERE collective_id=$1 AND project_id=$2 AND agent_id=$3 AND subject=$4`,
			collectiveID, sh.projectID, sh.agentID, sh.subject); err != nil {
			return err
		}
		if err := writeACLAudit(ctx, tx, collectiveID, sh.agentID, changedBy, before, reason); err != nil {
			return err
		}
	}
	return nil
}

// emitOutbox writes one outbox event inside an existing transaction, so the
// event can never disagree with the row that produced it (the pattern from
// acl_store.ReplaceACLs). payload is JSON-marshalled.
func emitOutbox(ctx context.Context, tx pgx.Tx, collectiveID, eventType string, payload map[string]any) error {
	body, _ := json.Marshal(payload)
	_, err := tx.Exec(ctx,
		`INSERT INTO outbox_events (collective_id, event_type, payload) VALUES ($1, $2, $3)`,
		collectiveID, eventType, body)
	return err
}
