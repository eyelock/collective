package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// listTruncationLimit mirrors the LIMIT 500 defensive cap on domain-bounded
// list queries across this package (ADR-0139 S5) — ACL entries, workspace/
// project members and agents, tokens, invitations, channels. #394 interim
// mitigation: log a warning when a list hits the cap, so silent truncation
// is observable in production.
const listTruncationLimit = 500

// partnerRef is an (id, username) pair for a partner in a collective. Used by
// the C2 ACL projections that enumerate every partner.
type partnerRef struct {
	ID       string
	Username string
}

// collectiveMember is a partner plus the collective-scoped roles they hold —
// the row shape the admin console's members table wants (Phase 3 #10). Roles
// is the set of role slugs assigned at collective scope (today only
// "collective.admin"); empty for a plain Partner. Workspace-scoped roles are a
// per-workspace concern (the Settings/Members page), not a collective one.
type collectiveMember struct {
	ID       string   `json:"partner_id"`
	Username string   `json:"username"`
	Roles    []string `json:"roles"`
	// RoleNames are the roles' human display names (roles.name), index-aligned
	// with Roles — slugs are for checks (ADR-0015), names are for screens.
	RoleNames []string `json:"role_names"`
	// Tier distinguishes full Partners from Associates (ADR-0077: associates
	// are partner rows whose membership lives in network_membership). The
	// admin console gates collective-role grants on it.
	Tier string `json:"tier"`
	// DeactivatedAt is non-nil when the member has been soft-deactivated
	// (ADR-0142). Admin callers see deactivated members in the list.
	DeactivatedAt *time.Time `json:"deactivated_at,omitempty"`
}

// aclReasonSQL reads an acl_changes reason (alias `c`) with a project id in it
// replaced by the project's name, joined as `pr` by aclReasonJoin. The stored
// audit row is left as written.
const (
	aclReasonSQL  = `COALESCE(replace(c.reason, pr.id::text, pr.display_name), c.reason, '')`
	aclReasonJoin = `LEFT JOIN projects pr ON pr.collective_id = c.collective_id AND position(pr.id::text in c.reason) > 0`
)

// aclChangeEntry is one row of the collective-wide ACL audit trail — a flat,
// list-friendly projection of acl_changes (no before/after snapshots; the
// per-agent ACL history page carries those). For the admin console's audit view.
type aclChangeEntry struct {
	AgentID   string `json:"agent_id"`
	AgentName string `json:"agent_name"`
	ChangedBy string `json:"changed_by"` // username
	Reason    string `json:"reason"`
	ChangedAt string `json:"changed_at"` // RFC3339
}

// aclStore is the data-access seam for agent ACL management (ADR-0030),
// covering both the GET/PUT set in agent_acls.go and the C2 visibility
// endpoints in agent_acls_c2.go. The handlers depend on this interface, not on
// *pgxpool.Pool, so their validation/decision logic — and the pure projection
// helpers (explainAccess / buildACLDiff / buildEffective) — can be unit-tested
// with a fake. pgxACLStore is the production implementation; the SQL, including
// the ADR-0019 audit-snapshot transaction in ReplaceACLs, is moved verbatim
// from the former inline queries, so behaviour is unchanged and the Wave 1 C2
// E2E remains the safety net.
type aclStore interface {
	// AgentMeta loads (owner_partner, workspace_id) for an agent, scoped by
	// collective. pgx.ErrNoRows if absent.
	AgentMeta(ctx context.Context, collectiveID, agentID string) (ownerPartner, workspaceID string, err error)

	// ListACLs returns the current ACL set ordered by subject — the shape the
	// list endpoint and the PUT before-snapshot both want.
	ListACLs(ctx context.Context, collectiveID, agentID string) ([]aclRow, error)

	// LoadACLRows returns the current ACL set in the decideAccess-friendly
	// shape (unordered — order is irrelevant to resolution).
	LoadACLRows(ctx context.Context, collectiveID, agentID string) ([]ACLRow, error)

	// ListCollectivePartners returns every (id, username) in the collective.
	ListCollectivePartners(ctx context.Context, collectiveID string) ([]partnerRef, error)

	// ListCollectiveMembers returns Partners in the collective with the
	// collective-scoped role slugs they hold — the admin console's members
	// view (Phase 3 #10). limit/offset enable cursor-free pagination.
	ListCollectiveMembers(ctx context.Context, collectiveID string, limit, offset int) ([]collectiveMember, error)
	// CountCollectiveMembers returns the total number of Partners in the
	// collective — the page-independent size behind the members list's
	// X-Total-Count (ADR-0139 §8). Cheap COUNT(*) over the collective scope.
	CountCollectiveMembers(ctx context.Context, collectiveID string) (int, error)
	// IsAssociateTier reports whether a partner's membership is associate-tier
	// (ADR-0077) — collective-scoped privileged roles are Partner-only.
	IsAssociateTier(ctx context.Context, collectiveID, partnerID string) (bool, error)

	// ListCollectiveACLChanges returns the collective-wide ACL audit trail
	// (acl_changes, ADR-0019), most recent first, capped at limit — the admin
	// console's audit view (Phase 3 #10).
	ListCollectiveACLChanges(ctx context.Context, collectiveID string, limit int) ([]aclChangeEntry, error)

	// ReplaceACLs atomically wipes + reinserts the ACL set, writes the
	// before/after audit row to acl_changes, and emits an acl.changed outbox
	// event — all in one transaction (ADR-0019: audit can never disagree with
	// reality). before is the pre-change snapshot captured by the caller.
	ReplaceACLs(ctx context.Context, collectiveID, agentID, changedBy string, acls, before []aclRow, reason string) error

	// ACLHistory returns the audit trail (most recent first), with before/after
	// snapshots decoded and timestamps in RFC3339, bounded by limit/offset
	// (ADR-0139).
	ACLHistory(ctx context.Context, collectiveID, agentID string, limit, offset int) ([]historyEntry, error)

	// LookupUsername resolves a partner id to its username within the
	// collective. Empty string (no error surfaced to caller) if absent.
	LookupUsername(ctx context.Context, collectiveID, partnerID string) (string, error)
}

// pgxACLStore is the Postgres-backed aclStore.
type pgxACLStore struct {
	pool *pgxpool.Pool
}

func (s pgxACLStore) AgentMeta(ctx context.Context, collectiveID, agentID string) (ownerPartner, workspaceID string, err error) {
	// COALESCE to '' so a collective-owned agent (NULL owner_partner/workspace,
	// ADR-0094) loads cleanly into strings rather than failing the scan.
	err = s.pool.QueryRow(ctx,
		`SELECT COALESCE(owner_partner::text,''), COALESCE(workspace_id::text,'') FROM agents WHERE collective_id = $1 AND id = $2`,
		collectiveID, agentID).Scan(&ownerPartner, &workspaceID)
	return
}

func (s pgxACLStore) ListACLs(ctx context.Context, collectiveID, agentID string) ([]aclRow, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT subject, level FROM agent_acls WHERE collective_id = $1 AND agent_id = $2 ORDER BY subject LIMIT 500`,
		collectiveID, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []aclRow{}
	for rows.Next() {
		var v aclRow
		if err := rows.Scan(&v.Subject, &v.Level); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if len(out) == listTruncationLimit {
		slog.Default().Warn("ACL list truncated at LIMIT cap",
			"collective_id", collectiveID, "agent_id", agentID, "limit", listTruncationLimit)
	}
	return out, rows.Err()
}

func (s pgxACLStore) LoadACLRows(ctx context.Context, collectiveID, agentID string) ([]ACLRow, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT subject, level FROM agent_acls WHERE collective_id = $1 AND agent_id = $2 LIMIT 500`,
		collectiveID, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ACLRow{}
	for rows.Next() {
		var v ACLRow
		if err := rows.Scan(&v.Subject, &v.Level); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if len(out) == listTruncationLimit {
		slog.Default().Warn("ACL list truncated at LIMIT cap",
			"collective_id", collectiveID, "agent_id", agentID, "limit", listTruncationLimit)
	}
	return out, rows.Err()
}

func (s pgxACLStore) ListCollectivePartners(ctx context.Context, collectiveID string) ([]partnerRef, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id::text, username FROM partners WHERE collective_id = $1 ORDER BY username`, collectiveID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []partnerRef{}
	for rows.Next() {
		var p partnerRef
		if err := rows.Scan(&p.ID, &p.Username); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// associateTierSQL is true for the partner idExpr names when they stand below
// Partner: a live associate edge, or a past one with no approved nomination.
// It is the same rule as the member list's (memberVisibilityCTE), so promotion
// reads the same on every surface.
func associateTierSQL(idExpr string) string {
	return `EXISTS (
		SELECT 1 FROM network_membership nm
		WHERE nm.collective_id = $1 AND nm.member_partner_id = ` + idExpr + ` AND nm.tier = 'associate'
		  AND (nm.status = 'active' OR NOT EXISTS (
		        SELECT 1 FROM nominations n
		        WHERE n.collective_id = $1 AND n.associate_partner_id = ` + idExpr + ` AND n.status = 'approved'))
	)`
}

// IsAssociateTier reports whether a partner's membership is associate-tier
// (ADR-0077) — collective-scoped privileged roles are Partner-only.
func (s pgxACLStore) IsAssociateTier(ctx context.Context, collectiveID, partnerID string) (bool, error) {
	var is bool
	err := s.pool.QueryRow(ctx, `SELECT `+associateTierSQL("$2::uuid"), collectiveID, partnerID).Scan(&is)
	return is, err
}

func (s pgxACLStore) ListCollectiveMembers(ctx context.Context, collectiveID string, limit, offset int) ([]collectiveMember, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT p.id::text, p.username,
		       COALESCE(
		         array_agg(DISTINCT r.slug ORDER BY r.slug) FILTER (WHERE r.slug IS NOT NULL),
		         '{}'
		       ) AS roles,
		       COALESCE(
		         array_agg(DISTINCT r.name ORDER BY r.name) FILTER (WHERE r.name IS NOT NULL),
		         '{}'
		       ) AS role_names,
		       `+associateTierSQL("p.id")+` AS is_associate,
		       p.deactivated_at
		FROM partners p
		LEFT JOIN role_assignments ra
		  ON ra.partner_id = p.id
		 AND ra.scope_type = 'collective'
		 AND ra.scope_id = $1
		LEFT JOIN roles r ON r.id = ra.role_id
		WHERE p.collective_id = $1
		GROUP BY p.id, p.username, p.deactivated_at
		ORDER BY p.username
		LIMIT $2 OFFSET $3
	`, collectiveID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []collectiveMember{}
	for rows.Next() {
		var m collectiveMember
		var isAssociate bool
		if err := rows.Scan(&m.ID, &m.Username, &m.Roles, &m.RoleNames, &isAssociate, &m.DeactivatedAt); err != nil {
			return nil, err
		}
		m.Tier = "partner"
		if isAssociate {
			m.Tier = "associate"
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s pgxACLStore) CountCollectiveMembers(ctx context.Context, collectiveID string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM partners WHERE collective_id = $1`, collectiveID).Scan(&n)
	return n, err
}

func (s pgxACLStore) ListCollectiveACLChanges(ctx context.Context, collectiveID string, limit int) ([]aclChangeEntry, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT c.agent_id::text, COALESCE(a.name, ''), COALESCE(p.username, ''),
		       `+aclReasonSQL+`, c.changed_at
		FROM acl_changes c
		LEFT JOIN agents a ON a.id = c.agent_id
		LEFT JOIN partners p ON p.id = c.changed_by
		`+aclReasonJoin+`
		WHERE c.collective_id = $1
		ORDER BY c.changed_at DESC
		LIMIT $2
	`, collectiveID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []aclChangeEntry{}
	for rows.Next() {
		var e aclChangeEntry
		var changedAt time.Time
		if err := rows.Scan(&e.AgentID, &e.AgentName, &e.ChangedBy, &e.Reason, &changedAt); err != nil {
			return nil, err
		}
		e.ChangedAt = changedAt.UTC().Format(time.RFC3339)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s pgxACLStore) ReplaceACLs(ctx context.Context, collectiveID, agentID, changedBy string, acls, before []aclRow, reason string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Replace: wipe then insert.
	if _, err := tx.Exec(ctx,
		`DELETE FROM agent_acls WHERE collective_id = $1 AND agent_id = $2`, collectiveID, agentID); err != nil {
		return err
	}
	for _, row := range acls {
		if _, err := tx.Exec(ctx,
			`INSERT INTO agent_acls (collective_id, agent_id, subject, level) VALUES ($1, $2, $3, $4)`,
			collectiveID, agentID, row.Subject, row.Level); err != nil {
			return err
		}
	}

	// Write audit row (C2). Same tx as the wipe/insert and the outbox event —
	// audit can never disagree with reality.
	beforeJSON, _ := json.Marshal(before)
	afterJSON, _ := json.Marshal(acls)
	var reasonOpt any
	if reason != "" {
		reasonOpt = reason
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO acl_changes (collective_id, agent_id, changed_by, before_snapshot, after_snapshot, reason)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, collectiveID, agentID, changedBy, beforeJSON, afterJSON, reasonOpt); err != nil {
		return err
	}

	// Emit acl.changed event for any cache layer downstream.
	payload, _ := json.Marshal(map[string]any{
		"collective_id": collectiveID,
		"agent_id":      agentID,
		"changed_by":    changedBy,
		"reason":        reason,
		"acls":          acls,
	})
	if _, err := tx.Exec(ctx,
		`INSERT INTO outbox_events (collective_id, event_type, payload) VALUES ($1, $2, $3)`,
		collectiveID, "acl.changed", payload); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

func (s pgxACLStore) ACLHistory(ctx context.Context, collectiveID, agentID string, limit, offset int) ([]historyEntry, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT c.id::text, c.changed_at, c.changed_by::text, p.username,
		       `+aclReasonSQL+`, c.before_snapshot::text, c.after_snapshot::text
		FROM acl_changes c
		JOIN partners p ON p.id = c.changed_by
		`+aclReasonJoin+`
		WHERE c.collective_id = $1 AND c.agent_id = $2
		ORDER BY c.changed_at DESC
		LIMIT $3 OFFSET $4
	`, collectiveID, agentID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []historyEntry{}
	for rows.Next() {
		var e historyEntry
		var beforeStr, afterStr string
		var changedAt time.Time
		if err := rows.Scan(&e.ID, &changedAt, &e.ChangedByID, &e.ChangedByUsername, &e.Reason, &beforeStr, &afterStr); err != nil {
			return nil, err
		}
		e.ChangedAt = changedAt.UTC().Format(time.RFC3339)
		_ = json.Unmarshal([]byte(beforeStr), &e.BeforeSnapshot)
		_ = json.Unmarshal([]byte(afterStr), &e.AfterSnapshot)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s pgxACLStore) LookupUsername(ctx context.Context, collectiveID, partnerID string) (string, error) {
	var username string
	err := s.pool.QueryRow(ctx,
		`SELECT username FROM partners WHERE collective_id = $1 AND id = $2`,
		collectiveID, partnerID).Scan(&username)
	return username, err
}
