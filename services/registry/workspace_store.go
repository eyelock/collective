package main

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// workspaceStore is the data-access seam for the workspaces concern (ADR-0030):
// workspace CRUD + transfer, membership, and workspace-scoped agents. The
// handlers in workspaces.go / workspace_members.go / workspace_agents.go (and
// the shared resolve helpers in helpers.go) depend on this interface, not on
// *pgxpool.Pool directly, so their validation/decision branches can be
// unit-tested with a fake. pgxWorkspaceStore is the production implementation;
// the SQL — including the multi-statement transactions — is moved verbatim
// from the former inline queries, so behaviour is unchanged and the Wave 1 C1
// E2E remains the safety net.
type workspaceStore interface {
	// --- shared resolves (used across the registry, not just this concern) ---
	ResolveWorkspace(ctx context.Context, collectiveID, slug string) (string, error)
	ResolvePartnerByUsername(ctx context.Context, collectiveID, username string) (string, error)
	WorkspaceOfAgent(ctx context.Context, collectiveID, agentID string) (string, error)
	// AgentScope loads (owner_scope, workspace_id) for an agent (ADR-0094) so a
	// handler can pick the right gate: partner agents use the workspace
	// permission; collective agents (NULL workspace) use agent:manage_collective.
	AgentScope(ctx context.Context, collectiveID, agentID string) (ownerScope, workspaceID string, err error)
	// WorkspaceOwnerScope loads a workspace's owner_scope (ADR-0134) so a skill
	// handler can branch its gate: a 'collective' workspace requires
	// agent:manage_collective at collective scope; a 'partner' workspace keeps
	// the workspace-scoped skill permission.
	WorkspaceOwnerScope(ctx context.Context, collectiveID, workspaceID string) (string, error)

	// --- workspaces ---
	ListWorkspaces(ctx context.Context, caller, collectiveID string) ([]WorkspaceListItem, error)
	OwnedWorkspaceSlug(ctx context.Context, collectiveID, caller string) (string, error)
	CreateWorkspaceWithOwner(ctx context.Context, collectiveID, slug, displayName, description, caller string) (string, error)
	LoadWorkspace(ctx context.Context, workspaceID string) (Workspace, error)
	UpdateWorkspace(ctx context.Context, setClause string, args []any) error
	CountRecentActivity(ctx context.Context, workspaceID string) (int64, error)
	DeleteWorkspace(ctx context.Context, workspaceID string) error
	TransferOwnership(ctx context.Context, workspaceID, collectiveID, caller, newOwnerID string) error

	// --- members ---
	ListMembers(ctx context.Context, workspaceID string) ([]memberView, error)
	AddMember(ctx context.Context, partnerID, roleID, workspaceID, collectiveID, caller string) error
	CountWorkspaceOwners(ctx context.Context, workspaceID string) (int64, error)
	IsWorkspaceOwner(ctx context.Context, workspaceID, partnerID string) (bool, error)
	RemoveMember(ctx context.Context, workspaceID, partnerID string) (int64, error)

	// --- workspace agents ---
	ListWorkspaceAgents(ctx context.Context, workspaceID string) ([]Agent, error)
	CreateAgent(ctx context.Context, collectiveID, workspaceID, caller string, req createAgentRequest) (string, error)
	SetAgentRequiresApproval(ctx context.Context, collectiveID, agentID string, requires bool) (int64, error)
	SetAgentSystemPrompt(ctx context.Context, collectiveID, agentID, systemPrompt string) (int64, error)
	SetAgentDescription(ctx context.Context, collectiveID, agentID, description string) (int64, error)
	SetAgentModel(ctx context.Context, collectiveID, agentID, vendor, model string) (int64, error)
	// SetAgentHidden sets/clears the ADR-0095 soft-hide on a partner-owned copy.
	SetAgentHidden(ctx context.Context, collectiveID, agentID string, hidden bool) (int64, error)
	DeleteAgent(ctx context.Context, collectiveID, agentID string) (int64, error)
	UpdateAgentRuntimeURL(ctx context.Context, collectiveID, agentID, runtimeURL string) (int64, error)
}

// pgxWorkspaceStore is the Postgres-backed workspaceStore.
type pgxWorkspaceStore struct {
	pool *pgxpool.Pool
}

// --- shared resolves --------------------------------------------------------

func (s pgxWorkspaceStore) ResolveWorkspace(ctx context.Context, collectiveID, slug string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		SELECT id::text FROM workspaces
		WHERE collective_id = $1 AND slug = $2
	`, collectiveID, slug).Scan(&id)
	return id, err
}

func (s pgxWorkspaceStore) ResolvePartnerByUsername(ctx context.Context, collectiveID, username string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		SELECT id::text FROM partners
		WHERE collective_id = $1 AND username = $2
	`, collectiveID, username).Scan(&id)
	return id, err
}

func (s pgxWorkspaceStore) WorkspaceOfAgent(ctx context.Context, collectiveID, agentID string) (string, error) {
	var wsID string
	err := s.pool.QueryRow(ctx,
		`SELECT workspace_id::text FROM agents WHERE collective_id = $1 AND id = $2`,
		collectiveID, agentID).Scan(&wsID)
	return wsID, err
}

// AgentScope returns (owner_scope, workspace_id) for an agent (ADR-0094). A
// collective-owned agent has a NULL workspace_id, COALESCEd to "" here.
func (s pgxWorkspaceStore) AgentScope(ctx context.Context, collectiveID, agentID string) (ownerScope, workspaceID string, err error) {
	err = s.pool.QueryRow(ctx,
		`SELECT owner_scope, COALESCE(workspace_id::text,'') FROM agents WHERE collective_id = $1 AND id = $2`,
		collectiveID, agentID).Scan(&ownerScope, &workspaceID)
	return
}

// WorkspaceOwnerScope returns a workspace's owner_scope (ADR-0134): 'partner'
// (the default) or 'collective' (the collective workspace). collective_id scopes
// the lookup to the tenant (ADR-0014).
func (s pgxWorkspaceStore) WorkspaceOwnerScope(ctx context.Context, collectiveID, workspaceID string) (string, error) {
	var scope string
	err := s.pool.QueryRow(ctx,
		`SELECT owner_scope FROM workspaces WHERE collective_id = $1 AND id = $2`,
		collectiveID, workspaceID).Scan(&scope)
	return scope, err
}

// --- workspaces -------------------------------------------------------------

func (s pgxWorkspaceStore) ListWorkspaces(ctx context.Context, caller, collectiveID string) ([]WorkspaceListItem, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT
		  w.id::text, w.collective_id::text, w.slug, w.display_name,
		  COALESCE(w.description, ''), w.public, w.created_at,
		  COALESCE(op.username, ''),
		  COALESCE(my_role.slug, '')
		FROM workspaces w
		LEFT JOIN role_assignments my_ra
		  ON my_ra.scope_type = 'workspace' AND my_ra.scope_id = w.id
		 AND my_ra.partner_id = $1
		LEFT JOIN roles my_role ON my_role.id = my_ra.role_id
		LEFT JOIN role_assignments owner_ra
		  ON owner_ra.scope_type = 'workspace' AND owner_ra.scope_id = w.id
		 AND owner_ra.role_id = (SELECT id FROM roles WHERE slug = 'workspace.owner' AND collective_id IS NULL)
		LEFT JOIN partners op ON op.id = owner_ra.partner_id
		WHERE w.collective_id = $2
		  AND (w.public = true OR my_ra.partner_id = $1)
		ORDER BY w.slug
		LIMIT 500
	`, caller, collectiveID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []WorkspaceListItem{}
	for rows.Next() {
		var v WorkspaceListItem
		if err := rows.Scan(&v.ID, &v.CollectiveID, &v.Slug, &v.DisplayName, &v.Description, &v.Public, &v.CreatedAt, &v.OwnerUsername, &v.MyRole); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if len(out) == listTruncationLimit {
		slog.Default().Warn("workspace list truncated at LIMIT cap",
			"collective_id", collectiveID, "caller", caller, "limit", listTruncationLimit)
	}
	return out, rows.Err()
}

func (s pgxWorkspaceStore) OwnedWorkspaceSlug(ctx context.Context, collectiveID, caller string) (string, error) {
	var existingSlug string
	err := s.pool.QueryRow(ctx, `
		SELECT w.slug
		FROM workspaces w
		JOIN role_assignments ra ON ra.scope_type = 'workspace' AND ra.scope_id = w.id
		WHERE w.collective_id = $1
		  AND ra.partner_id = $2
		  AND ra.role_id = (SELECT id FROM roles WHERE slug = 'workspace.owner' AND collective_id IS NULL)
		LIMIT 1
	`, collectiveID, caller).Scan(&existingSlug)
	return existingSlug, err
}

func (s pgxWorkspaceStore) CreateWorkspaceWithOwner(ctx context.Context, collectiveID, slug, displayName, description, caller string) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var workspaceID string
	err = tx.QueryRow(ctx, `
		INSERT INTO workspaces (collective_id, slug, display_name, description)
		VALUES ($1, $2, $3, NULLIF($4, ''))
		RETURNING id::text
	`, collectiveID, slug, displayName, description).Scan(&workspaceID)
	if err != nil {
		return "", err
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id, granted_by)
		VALUES (
		  $1,
		  (SELECT id FROM roles WHERE slug = 'workspace.owner' AND collective_id IS NULL),
		  'workspace', $2, $3, $1
		)
	`, caller, workspaceID, collectiveID)
	if err != nil {
		return "", err
	}

	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return workspaceID, nil
}

func (s pgxWorkspaceStore) LoadWorkspace(ctx context.Context, workspaceID string) (Workspace, error) {
	var ws Workspace
	err := s.pool.QueryRow(ctx, `
		SELECT
		  w.id::text, w.collective_id::text, w.slug, w.display_name,
		  COALESCE(w.description, ''), w.public, w.created_at,
		  COALESCE(op.username, ''), COALESCE(w.timezone, ''), w.default_engagement_level
		FROM workspaces w
		LEFT JOIN role_assignments owner_ra
		  ON owner_ra.scope_type = 'workspace' AND owner_ra.scope_id = w.id
		 AND owner_ra.role_id = (SELECT id FROM roles WHERE slug = 'workspace.owner' AND collective_id IS NULL)
		LEFT JOIN partners op ON op.id = owner_ra.partner_id
		WHERE w.id = $1
	`, workspaceID).Scan(&ws.ID, &ws.CollectiveID, &ws.Slug, &ws.DisplayName, &ws.Description, &ws.Public, &ws.CreatedAt, &ws.OwnerUsername, &ws.Timezone, &ws.DefaultEngagementLevel)
	return ws, err
}

func (s pgxWorkspaceStore) UpdateWorkspace(ctx context.Context, setClause string, args []any) error {
	_, err := s.pool.Exec(ctx, `UPDATE workspaces SET `+setClause+` WHERE id = $1`, args...)
	return err
}

func (s pgxWorkspaceStore) CountRecentActivity(ctx context.Context, workspaceID string) (int64, error) {
	var recent int64
	err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM interactions i
		JOIN agents a ON a.id = i.agent_id
		WHERE a.workspace_id = $1
		  AND i.recorded_at > now() - interval '30 days'
		  AND NOT i.is_test
	`, workspaceID).Scan(&recent)
	return recent, err
}

// workspaceInUseError says DeleteWorkspace was refused because rows in table
// still depend on the workspace.
type workspaceInUseError struct{ table string }

func (e *workspaceInUseError) Error() string {
	return "workspace still referenced by " + e.table
}

// reason is the refusal as the caller reads it.
func (e *workspaceInUseError) reason() string {
	what, ok := map[string]string{
		"agents":       "agents",
		"agent_drafts": "agent drafts",
		"integrations": "integrations",
	}[e.table]
	if !ok {
		what = "records that depend on it"
	}
	return "workspace still has " + what + " and cannot be deleted; force=true does not override this"
}

func (s pgxWorkspaceStore) DeleteWorkspace(ctx context.Context, workspaceID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Role assignments scoped to this workspace are not FK-cascaded (scope_id
	// is generic). Clean them up explicitly.
	if _, err := tx.Exec(ctx,
		`DELETE FROM role_assignments WHERE scope_type = 'workspace' AND scope_id = $1`, workspaceID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM workspaces WHERE id = $1`, workspaceID); err != nil {
		// Some references to a workspace (agents among them) do not cascade, so
		// history is not destroyed with it. TableName is the referencing table.
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" {
			return &workspaceInUseError{table: pgErr.TableName}
		}
		return err
	}
	return tx.Commit(ctx)
}

func (s pgxWorkspaceStore) TransferOwnership(ctx context.Context, workspaceID, collectiveID, caller, newOwnerID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Revoke caller's owner role (if exists)
	if _, err := tx.Exec(ctx, `
		DELETE FROM role_assignments
		WHERE scope_type = 'workspace' AND scope_id = $1 AND partner_id = $2
		  AND role_id = (SELECT id FROM roles WHERE slug = 'workspace.owner' AND collective_id IS NULL)
	`, workspaceID, caller); err != nil {
		return err
	}
	// Grant owner to new partner
	if _, err := tx.Exec(ctx, `
		INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id, granted_by)
		VALUES (
		  $1,
		  (SELECT id FROM roles WHERE slug = 'workspace.owner' AND collective_id IS NULL),
		  'workspace', $2, $3, $4
		)
		ON CONFLICT (partner_id, role_id, scope_type, scope_id) DO NOTHING
	`, newOwnerID, workspaceID, collectiveID, caller); err != nil {
		return err
	}
	// Demote caller to co_admin (keep them around)
	if _, err := tx.Exec(ctx, `
		INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id, granted_by)
		VALUES (
		  $1,
		  (SELECT id FROM roles WHERE slug = 'workspace.co_admin' AND collective_id IS NULL),
		  'workspace', $2, $3, $1
		)
		ON CONFLICT (partner_id, role_id, scope_type, scope_id) DO NOTHING
	`, caller, workspaceID, collectiveID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// --- members ----------------------------------------------------------------

// ListMembers returns every workspace member, deactivated or not — deciding
// which the caller may SEE is the handler's job (ADR-0144's shared
// isDeactivated predicate, applied post-query so collective:admin can still
// see a frozen row with its timestamp while everyone else gets it stripped).
func (s pgxWorkspaceStore) ListMembers(ctx context.Context, workspaceID string) ([]memberView, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT p.id::text, p.username, p.display_name, r.slug, r.name, p.deactivated_at
		FROM role_assignments ra
		JOIN roles    r ON r.id = ra.role_id
		JOIN partners p ON p.id = ra.partner_id
		WHERE ra.scope_type = 'workspace' AND ra.scope_id = $1
		ORDER BY r.slug, p.username
		LIMIT 500
	`, workspaceID)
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
		slog.Default().Warn("workspace member list truncated at LIMIT cap",
			"workspace_id", workspaceID, "limit", listTruncationLimit)
	}
	return out, rows.Err()
}

func (s pgxWorkspaceStore) AddMember(ctx context.Context, partnerID, roleID, workspaceID, collectiveID, caller string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id, granted_by)
		VALUES ($1, $2, 'workspace', $3, $4, $5)
		ON CONFLICT (partner_id, role_id, scope_type, scope_id) DO NOTHING
	`, partnerID, roleID, workspaceID, collectiveID, caller)
	return err
}

func (s pgxWorkspaceStore) CountWorkspaceOwners(ctx context.Context, workspaceID string) (int64, error) {
	var ownerCount int64
	err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM role_assignments
		WHERE scope_type = 'workspace' AND scope_id = $1
		  AND role_id = (SELECT id FROM roles WHERE slug = 'workspace.owner' AND collective_id IS NULL)
	`, workspaceID).Scan(&ownerCount)
	return ownerCount, err
}

func (s pgxWorkspaceStore) IsWorkspaceOwner(ctx context.Context, workspaceID, partnerID string) (bool, error) {
	var isOwner bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
		  SELECT 1 FROM role_assignments
		  WHERE scope_type = 'workspace' AND scope_id = $1 AND partner_id = $2
		    AND role_id = (SELECT id FROM roles WHERE slug = 'workspace.owner' AND collective_id IS NULL)
		)`, workspaceID, partnerID).Scan(&isOwner)
	return isOwner, err
}

func (s pgxWorkspaceStore) RemoveMember(ctx context.Context, workspaceID, partnerID string) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM role_assignments
		WHERE scope_type = 'workspace' AND scope_id = $1 AND partner_id = $2
	`, workspaceID, partnerID)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// --- workspace agents -------------------------------------------------------

func (s pgxWorkspaceStore) ListWorkspaceAgents(ctx context.Context, workspaceID string) ([]Agent, error) {
	// LEFT JOIN (ADR-0134): the collective workspace holds collective-owned agents
	// whose owner_partner is NULL. An inner JOIN would silently drop them; the
	// LEFT JOIN keeps them and the COALESCEs emit "" for the missing owner.
	rows, err := s.pool.Query(ctx, `
		SELECT a.id::text, a.name, COALESCE(a.description, ''), a.classification,
		       COALESCE(a.owner_partner::text, ''), COALESCE(p.username, ''), a.system_prompt, a.response_field,
		       a.runtime_url,
		       COALESCE(to_char(a.withdrawn_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), '') AS withdrawn_at,
		       COALESCE(to_char(a.hidden_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), '') AS hidden_at,
		       a.requires_approval,
		       COALESCE(a.plugin_id::text, '') AS plugin_id,
		       COALESCE(a.frontmatter, '{}') AS frontmatter,
		       COALESCE(a.risk_level,''), COALESCE(a.preferred_model,''), COALESCE(a.preferred_vendor,''),
		       a.owner_scope
		FROM agents a
		LEFT JOIN partners p ON p.id = a.owner_partner
		WHERE a.workspace_id = $1
		ORDER BY a.name
		LIMIT 500
	`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Agent{}
	for rows.Next() {
		var a Agent
		if err := rows.Scan(&a.ID, &a.Name, &a.Description, &a.Classification, &a.OwnerPartner, &a.OwnerUsername, &a.SystemPrompt, &a.ResponseField, &a.RuntimeURL, &a.WithdrawnAt, &a.HiddenAt, &a.RequiresApproval, &a.PluginID, &a.Frontmatter, &a.RiskLevel, &a.PreferredModel, &a.PreferredVendor, &a.OwnerScope); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	if len(out) == listTruncationLimit {
		slog.Default().Warn("workspace agent list truncated at LIMIT cap",
			"workspace_id", workspaceID, "limit", listTruncationLimit)
	}
	return out, rows.Err()
}

func (s pgxWorkspaceStore) CreateAgent(ctx context.Context, collectiveID, workspaceID, caller string, req createAgentRequest) (string, error) {
	var agentID string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO agents (collective_id, workspace_id, owner_partner, name, description, classification, system_prompt, response_field, runtime_url, requires_approval, risk_level, preferred_model, preferred_vendor)
		VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6, $7, $8, $9, $10, NULLIF($11, ''), NULLIF($12, ''), $13)
		RETURNING id::text
	`, collectiveID, workspaceID, caller, req.Name, req.Description, req.Classification, req.SystemPrompt, req.ResponseField, req.RuntimeURL, req.RequiresApproval, req.RiskLevel, req.PreferredModel, req.PreferredVendor).Scan(&agentID)
	return agentID, err
}

func (s pgxWorkspaceStore) SetAgentRequiresApproval(ctx context.Context, collectiveID, agentID string, requires bool) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE agents SET requires_approval = $3 WHERE collective_id = $1 AND id = $2`,
		collectiveID, agentID, requires)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// errAgentInUse says DeleteAgent was refused because records still refer to the
// agent.
var errAgentInUse = errors.New("agent still referenced")

// errAgentIsFrontDesk says DeleteAgent was refused because a schedule setting
// names the agent as its front desk, which changing the setting releases.
var errAgentIsFrontDesk = errors.New("agent is a scheduling front desk")

// agentDeleteError names why the database refused to delete an agent.
func agentDeleteError(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23503" {
		return err
	}
	if pgErr.ConstraintName == "schedule_settings_agent_id_fkey" {
		return errAgentIsFrontDesk
	}
	return errAgentInUse
}

func (s pgxWorkspaceStore) DeleteAgent(ctx context.Context, collectiveID, agentID string) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM agents WHERE collective_id = $1 AND id = $2`, collectiveID, agentID)
	if err != nil {
		// Questions, reviews and other records do not cascade from their agent,
		// so history is not destroyed with it. Its eval suite and runs do, as
		// its prompt goes with it (ADR-0177 §3).
		return 0, agentDeleteError(err)
	}
	return tag.RowsAffected(), nil
}

// UpdateAgentRuntimeURL repoints (or clears, with "") an agent's Partner-hosted
// runtime URL — the only mutable field on an existing agent today (ADR-0038).
// runtime_url is NOT NULL DEFAULT ” so the empty string is stored verbatim
// (revert to the local/concierge path). Owner-gating is enforced in the handler.
func (s pgxWorkspaceStore) UpdateAgentRuntimeURL(ctx context.Context, collectiveID, agentID, runtimeURL string) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE agents SET runtime_url = $3 WHERE collective_id = $1 AND id = $2`,
		collectiveID, agentID, runtimeURL)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s pgxWorkspaceStore) SetAgentSystemPrompt(ctx context.Context, collectiveID, agentID, systemPrompt string) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE agents SET system_prompt = $3 WHERE collective_id = $1 AND id = $2`,
		collectiveID, agentID, systemPrompt)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s pgxWorkspaceStore) SetAgentDescription(ctx context.Context, collectiveID, agentID, description string) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE agents SET description = NULLIF($3, '') WHERE collective_id = $1 AND id = $2`,
		collectiveID, agentID, description)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// SetAgentModel pins the agent's vendor + model as a pair (ADR-0119). The
// columns are NOT NULL DEFAULT ” — an empty string clears the pin (inherit the
// collective/platform default), so no NULLIF is needed.
func (s pgxWorkspaceStore) SetAgentModel(ctx context.Context, collectiveID, agentID, vendor, model string) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE agents SET preferred_vendor = $3, preferred_model = $4 WHERE collective_id = $1 AND id = $2`,
		collectiveID, agentID, vendor, model)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// SetAgentHidden sets/clears hidden_at (ADR-0095). The owner_scope guard is
// belt-and-braces — the handler already refuses collective agents.
func (s pgxWorkspaceStore) SetAgentHidden(ctx context.Context, collectiveID, agentID string, hidden bool) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE agents SET hidden_at = CASE WHEN $3 THEN now() ELSE NULL END
		WHERE collective_id = $1 AND id = $2 AND owner_scope = 'partner'
	`, collectiveID, agentID, hidden)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
