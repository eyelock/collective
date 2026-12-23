package main

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
)

// projectStore is the data-access seam for the collaboration-projects concern
// (ADR-0030 / ADR-0045): project CRUD + lifecycle, Partner membership (via
// role_assignments at scope_type='project'), and agent membership
// (project_agents). The handlers in projects.go depend on this interface, not
// on *pgxpool.Pool, so their validation/decision branches are unit-testable
// with a fake. Structured work (tasks) moved to the gateway tickets table
// (ADR-0072); the registry's task/deliverable tables and code are gone.
// pgxProjectStore is the production implementation; everything here is SQL only.
type projectStore interface {
	// --- projects ---
	ResolveProject(ctx context.Context, collectiveID, slug string) (string, error)
	ListProjects(ctx context.Context, caller, collectiveID string) ([]ProjectListItem, error)
	CreateProjectWithOwner(ctx context.Context, collectiveID, slug, displayName, description, caller string) (string, error)
	LoadProject(ctx context.Context, projectID string) (Project, error)
	UpdateProject(ctx context.Context, setClause string, args []any) error

	// --- Partner members (role_assignments, scope 'project') ---
	ListPartnerMembers(ctx context.Context, projectID string) ([]memberView, error)
	AddPartnerMember(ctx context.Context, partnerID, roleID, projectID, collectiveID, caller string) error
	RemovePartnerMember(ctx context.Context, projectID, partnerID string) (int64, error)
	CountProjectOwners(ctx context.Context, projectID string) (int64, error)
	IsProjectOwner(ctx context.Context, projectID, partnerID string) (bool, error)

	// IsProjectMember reports whether a Partner holds any project-scoped role on
	// the project — the "subject must be a member" guard for a share (ADR-0077).
	IsProjectMember(ctx context.Context, projectID, partnerID string) (bool, error)

	// --- agent shares (project_shares; ADR-0077 §3) ---
	ListShares(ctx context.Context, projectID string) ([]projectShareView, error)
	// ShareAgent grants a member access to an owned agent: upsert the agent_acls
	// row, write the project_shares mirror + the ADR-0019 audit snapshot, emit
	// acl.changed — atomically.
	ShareAgent(ctx context.Context, collectiveID, projectID, agentID, memberID, level, changedBy string) error
	// RevokeShare deletes one share's agent_acls row + mirror, audited — atomically.
	RevokeShare(ctx context.Context, collectiveID, projectID, agentID, memberID, changedBy string) error
	// ArchiveProjectCascade closes the project AND cascade-revokes exactly its
	// project_shares ACL rows in one transaction (ADR-0077 §3 / FR77, re-anchored).
	ArchiveProjectCascade(ctx context.Context, collectiveID, projectID, changedBy string) (revokedShares int, err error)

	// --- agent members (project_agents) ---
	ListAgentMembers(ctx context.Context, projectID string) ([]ProjectAgent, error)
	// ResolveAgentOwner returns the agent's owner_partner within the collective,
	// or pgx.ErrNoRows if no such agent exists. Used to validate an agent before
	// admitting it and to denormalise owner_partner onto the membership row.
	ResolveAgentOwner(ctx context.Context, collectiveID, agentID string) (string, error)
	AddAgentMember(ctx context.Context, collectiveID, projectID, agentID, ownerPartner, addedBy string) error
	RemoveAgentMember(ctx context.Context, projectID, agentID string) (int64, error)
}

// pgxProjectStore is the Postgres-backed projectStore.
type pgxProjectStore struct {
	pool *pgxpool.Pool
}

// --- projects ---------------------------------------------------------------

func (s pgxProjectStore) ResolveProject(ctx context.Context, collectiveID, slug string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		SELECT id::text FROM projects
		WHERE collective_id = $1 AND slug = $2
	`, collectiveID, slug).Scan(&id)
	return id, err
}

func (s pgxProjectStore) ListProjects(ctx context.Context, caller, collectiveID string) ([]ProjectListItem, error) {
	// Projects are not public — a Partner sees a project iff they hold a
	// project-scoped role on it (membership == a role_assignment, ADR-0045).
	rows, err := s.pool.Query(ctx, `
		SELECT
		  pr.id::text, pr.collective_id::text, pr.slug, pr.display_name,
		  COALESCE(pr.description, ''), pr.status, pr.created_by_partner::text, pr.created_at,
		  COALESCE(my_role.slug, '')
		FROM projects pr
		JOIN role_assignments my_ra
		  ON my_ra.scope_type = 'project' AND my_ra.scope_id = pr.id
		 AND my_ra.partner_id = $1
		JOIN roles my_role ON my_role.id = my_ra.role_id
		WHERE pr.collective_id = $2
		ORDER BY pr.slug
		LIMIT 500
	`, caller, collectiveID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []ProjectListItem{}
	for rows.Next() {
		var v ProjectListItem
		if err := rows.Scan(&v.ID, &v.CollectiveID, &v.Slug, &v.DisplayName, &v.Description, &v.Status, &v.CreatedBy, &v.CreatedAt, &v.MyRole); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if len(out) == listTruncationLimit {
		slog.Default().Warn("project list truncated at LIMIT cap",
			"collective_id", collectiveID, "caller", caller, "limit", listTruncationLimit)
	}
	return out, rows.Err()
}

func (s pgxProjectStore) CreateProjectWithOwner(ctx context.Context, collectiveID, slug, displayName, description, caller string) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var projectID string
	err = tx.QueryRow(ctx, `
		INSERT INTO projects (collective_id, slug, display_name, description, created_by_partner)
		VALUES ($1, $2, $3, NULLIF($4, ''), $5)
		RETURNING id::text
	`, collectiveID, slug, displayName, description, caller).Scan(&projectID)
	if err != nil {
		return "", err
	}

	// Bootstrap exception (ADR-0045): the creator is granted project.owner in
	// the same transaction, since no project-scoped role could pre-exist.
	_, err = tx.Exec(ctx, `
		INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id, granted_by)
		VALUES (
		  $1,
		  (SELECT id FROM roles WHERE slug = 'project.owner' AND collective_id IS NULL),
		  'project', $2, $3, $1
		)
	`, caller, projectID, collectiveID)
	if err != nil {
		return "", err
	}

	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return projectID, nil
}

func (s pgxProjectStore) LoadProject(ctx context.Context, projectID string) (Project, error) {
	var p Project
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, collective_id::text, slug, display_name,
		       COALESCE(description, ''), status, created_by_partner::text, created_at
		FROM projects WHERE id = $1
	`, projectID).Scan(&p.ID, &p.CollectiveID, &p.Slug, &p.DisplayName, &p.Description, &p.Status, &p.CreatedBy, &p.CreatedAt)
	return p, err
}

func (s pgxProjectStore) UpdateProject(ctx context.Context, setClause string, args []any) error {
	_, err := s.pool.Exec(ctx, `UPDATE projects SET `+setClause+` WHERE id = $1`, args...)
	return err
}

// --- Partner members --------------------------------------------------------

// ListPartnerMembers returns every project member, deactivated or not — same
// shared-predicate handoff as workspace ListMembers (ADR-0144): the handler
// decides who gets to see a frozen row.
func (s pgxProjectStore) ListPartnerMembers(ctx context.Context, projectID string) ([]memberView, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT p.id::text, p.username, p.display_name, r.slug, r.name, p.deactivated_at
		FROM role_assignments ra
		JOIN roles    r ON r.id = ra.role_id
		JOIN partners p ON p.id = ra.partner_id
		WHERE ra.scope_type = 'project' AND ra.scope_id = $1
		ORDER BY r.slug, p.username
		LIMIT 500
	`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []memberView{}
	for rows.Next() {
		var m memberView
		if err := rows.Scan(&m.PartnerID, &m.Username, &m.DisplayName, &m.RoleSlug, &m.RoleName, &m.DeactivatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if len(out) == listTruncationLimit {
		slog.Default().Warn("project member list truncated at LIMIT cap",
			"project_id", projectID, "limit", listTruncationLimit)
	}
	return out, rows.Err()
}

func (s pgxProjectStore) AddPartnerMember(ctx context.Context, partnerID, roleID, projectID, collectiveID, caller string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id, granted_by)
		VALUES ($1, $2, 'project', $3, $4, $5)
		ON CONFLICT (partner_id, role_id, scope_type, scope_id) DO NOTHING
	`, partnerID, roleID, projectID, collectiveID, caller)
	return err
}

func (s pgxProjectStore) RemovePartnerMember(ctx context.Context, projectID, partnerID string) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM role_assignments
		WHERE scope_type = 'project' AND scope_id = $1 AND partner_id = $2
	`, projectID, partnerID)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s pgxProjectStore) CountProjectOwners(ctx context.Context, projectID string) (int64, error) {
	var n int64
	err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM role_assignments
		WHERE scope_type = 'project' AND scope_id = $1
		  AND role_id = (SELECT id FROM roles WHERE slug = 'project.owner' AND collective_id IS NULL)
	`, projectID).Scan(&n)
	return n, err
}

func (s pgxProjectStore) IsProjectOwner(ctx context.Context, projectID, partnerID string) (bool, error) {
	var isOwner bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
		  SELECT 1 FROM role_assignments
		  WHERE scope_type = 'project' AND scope_id = $1 AND partner_id = $2
		    AND role_id = (SELECT id FROM roles WHERE slug = 'project.owner' AND collective_id IS NULL)
		)`, projectID, partnerID).Scan(&isOwner)
	return isOwner, err
}

// --- agent members ----------------------------------------------------------

func (s pgxProjectStore) ListAgentMembers(ctx context.Context, projectID string) ([]ProjectAgent, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT pa.agent_id::text, a.name, pa.owner_partner::text, p.username, pa.added_by::text
		FROM project_agents pa
		JOIN agents   a ON a.id = pa.agent_id
		JOIN partners p ON p.id = pa.owner_partner
		WHERE pa.project_id = $1
		ORDER BY a.name
		LIMIT 500
	`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProjectAgent{}
	for rows.Next() {
		var a ProjectAgent
		if err := rows.Scan(&a.AgentID, &a.Name, &a.OwnerPartner, &a.OwnerUsername, &a.AddedBy); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	if len(out) == listTruncationLimit {
		slog.Default().Warn("project agent-member list truncated at LIMIT cap",
			"project_id", projectID, "limit", listTruncationLimit)
	}
	return out, rows.Err()
}

func (s pgxProjectStore) ResolveAgentOwner(ctx context.Context, collectiveID, agentID string) (string, error) {
	var owner string
	// COALESCE: collective-owned agents (ADR-0094) have NULL owner_partner;
	// the share handler rejects '' explicitly rather than failing the scan.
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(owner_partner::text, '') FROM agents WHERE collective_id = $1 AND id = $2
	`, collectiveID, agentID).Scan(&owner)
	return owner, err
}

func (s pgxProjectStore) AddAgentMember(ctx context.Context, collectiveID, projectID, agentID, ownerPartner, addedBy string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO project_agents (collective_id, project_id, agent_id, owner_partner, added_by)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (project_id, agent_id) DO NOTHING
	`, collectiveID, projectID, agentID, ownerPartner, addedBy)
	return err
}

func (s pgxProjectStore) RemoveAgentMember(ctx context.Context, projectID, agentID string) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM project_agents WHERE project_id = $1 AND agent_id = $2
	`, projectID, agentID)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// --- agent shares (ADR-0077 §3) ---------------------------------------------

// projectShareView is one agent shared into a project (FR7).
type projectShareView struct {
	AgentID        string `json:"agent_id"`
	AgentName      string `json:"agent_name"`
	Subject        string `json:"subject"`
	MemberUsername string `json:"member_username"`
}

func (s pgxProjectStore) IsProjectMember(ctx context.Context, projectID, partnerID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
		  SELECT 1 FROM role_assignments
		  WHERE scope_type='project' AND scope_id=$1 AND partner_id=$2
		)`, projectID, partnerID).Scan(&ok)
	return ok, err
}

func (s pgxProjectStore) ListShares(ctx context.Context, projectID string) ([]projectShareView, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT ps.agent_id::text, a.name, ps.subject, COALESCE(p.username,'')
		FROM project_shares ps
		JOIN agents a ON a.id = ps.agent_id
		LEFT JOIN partners p ON ('partner:' || p.id::text) = ps.subject
		WHERE ps.project_id = $1
		ORDER BY a.name
		LIMIT 500
	`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []projectShareView{}
	for rows.Next() {
		var v projectShareView
		if err := rows.Scan(&v.AgentID, &v.AgentName, &v.Subject, &v.MemberUsername); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if len(out) == listTruncationLimit {
		slog.Default().Warn("project share list truncated at LIMIT cap",
			"project_id", projectID, "limit", listTruncationLimit)
	}
	return out, rows.Err()
}

func (s pgxProjectStore) ShareAgent(ctx context.Context, collectiveID, projectID, agentID, memberID, level, changedBy string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	subject := "partner:" + memberID
	before, err := loadACLSnapshot(ctx, tx, collectiveID, agentID)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO agent_acls (collective_id, agent_id, subject, level)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (agent_id, subject) DO UPDATE SET level = EXCLUDED.level
	`, collectiveID, agentID, subject, level); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO project_shares (collective_id, project_id, agent_id, subject)
		VALUES ($1, $2, $3, $4) ON CONFLICT (project_id, agent_id, subject) DO NOTHING
	`, collectiveID, projectID, agentID, subject); err != nil {
		return err
	}
	if err := writeACLAudit(ctx, tx, collectiveID, agentID, changedBy, before,
		"shared into project "+projectID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s pgxProjectStore) RevokeShare(ctx context.Context, collectiveID, projectID, agentID, memberID, changedBy string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	sh := []projectShare{{projectID: projectID, agentID: agentID, subject: "partner:" + memberID}}
	if err := revokeShares(ctx, tx, collectiveID, sh, changedBy, "share revoked in project "+projectID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s pgxProjectStore) ArchiveProjectCascade(ctx context.Context, collectiveID, projectID, changedBy string) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Gather every share this project owns, then revoke each (audited).
	rows, err := tx.Query(ctx,
		`SELECT project_id::text, agent_id::text, subject FROM project_shares
		 WHERE collective_id=$1 AND project_id=$2`, collectiveID, projectID)
	if err != nil {
		return 0, err
	}
	var shares []projectShare
	for rows.Next() {
		var sh projectShare
		if err := rows.Scan(&sh.projectID, &sh.agentID, &sh.subject); err != nil {
			rows.Close()
			return 0, err
		}
		shares = append(shares, sh)
	}
	rows.Close()

	if err := revokeShares(ctx, tx, collectiveID, shares, changedBy, "project "+projectID+" closed"); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE projects SET status='archived' WHERE id=$1`, projectID); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return len(shares), nil
}
