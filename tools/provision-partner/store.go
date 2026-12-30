package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// store writes the platform-side rows direct mode needs: the partners row (whose
// id is the Keycloak partner_id attribute), the workspace, and the
// workspace.owner role grant — mirroring the baseline seed (00001_baseline.sql)
// and the nomination-approve path. There is no registry endpoint for this, so
// the writes are made directly and atomically.
type store struct {
	pool *pgxpool.Pool
}

func newStore(ctx context.Context, databaseURL string) (*store, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("connect to database: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return &store{pool: pool}, nil
}

func (s *store) Close() {
	if s.pool != nil {
		s.pool.Close()
	}
}

// partnerRow is what ExistingPartner / ProvisionPartner return for reporting.
type partnerRow struct {
	PartnerID      string
	WorkspaceID    string
	TemplateCopies int
}

// ExistingPartner returns the partner + their workspace id if a partner with
// this username already exists in the collective — the idempotency check.
// Returns (nil, nil) when absent.
func (s *store) ExistingPartner(ctx context.Context, collectiveID, username string) (*partnerRow, error) {
	var pid, wsID string
	err := s.pool.QueryRow(ctx, `
		SELECT p.id::text, COALESCE(w.id::text, '')
		FROM partners p
		LEFT JOIN workspaces w
		  ON w.collective_id = p.collective_id AND w.slug = p.username
		WHERE p.collective_id = $1 AND p.username = $2
	`, collectiveID, username).Scan(&pid, &wsID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &partnerRow{PartnerID: pid, WorkspaceID: wsID}, nil
}

// ProvisionPartner inserts the partner row (with a caller-chosen id so it can
// match the Keycloak partner_id attribute), the workspace (slug = username,
// ADR-0017 one-per-Partner), the workspace.owner grant, and a copy of each
// CURRENT collective template agent (ADR-0095 copy-on-create) — all in one
// transaction, so a copy failure rolls the whole partner-create back.
// grantedBy is the partner id recorded as the granter; passing the new
// partner's own id keeps the seed self-contained.
func (s *store) ProvisionPartner(ctx context.Context, collectiveID, partnerID, username, displayName string, collectiveAdmin bool) (partnerRow, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return partnerRow{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		INSERT INTO partners (id, collective_id, username, display_name)
		VALUES ($1, $2, $3, $4)
	`, partnerID, collectiveID, username, displayName); err != nil {
		return partnerRow{}, fmt.Errorf("insert partner: %w", err)
	}

	var workspaceID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO workspaces (collective_id, slug, display_name)
		VALUES ($1, $2, $3) RETURNING id::text
	`, collectiveID, username, displayName+"'s workspace").Scan(&workspaceID); err != nil {
		return partnerRow{}, fmt.Errorf("insert workspace: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id, granted_by)
		VALUES ($1, (SELECT id FROM roles WHERE slug='workspace.owner' AND collective_id IS NULL),
		        'workspace', $2, $3, $1)
	`, partnerID, workspaceID, collectiveID); err != nil {
		return partnerRow{}, fmt.Errorf("grant workspace.owner: %w", err)
	}

	// Baseline collective.member at collective scope — every partner-birth
	// path must assign it (20260606101600); channel:create and future
	// member-level grants hang here. No ON CONFLICT: this runs only for a
	// brand-new partner, so 0 rows means the role itself is missing.
	tag, err := tx.Exec(ctx, `
		INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id, granted_by)
		SELECT $1, r.id, 'collective', $2, $2, $1
		FROM roles r WHERE r.slug = 'collective.member' AND r.collective_id IS NULL
	`, partnerID, collectiveID)
	if err != nil {
		return partnerRow{}, fmt.Errorf("grant collective.member: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return partnerRow{}, fmt.Errorf("grant collective.member: system role not found — is the database migrated?")
	}

	if collectiveAdmin {
		tag, err = tx.Exec(ctx, `
			INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id, granted_by)
			SELECT $1, r.id, 'collective', $2, $2, $1
			FROM roles r WHERE r.slug = 'collective.admin' AND r.collective_id IS NULL
		`, partnerID, collectiveID)
		if err != nil {
			return partnerRow{}, fmt.Errorf("grant collective.admin: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return partnerRow{}, fmt.Errorf("grant collective.admin: system role not found — is the database migrated?")
		}
	}

	copies, err := copyTemplateAgents(ctx, tx, collectiveID, partnerID, workspaceID)
	if err != nil {
		return partnerRow{}, fmt.Errorf("copy template agents: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return partnerRow{}, err
	}
	return partnerRow{PartnerID: partnerID, WorkspaceID: workspaceID, TemplateCopies: copies}, nil
}

// templateAgent is one collective template row (ADR-0095) read for copying.
type templateAgent struct {
	ID             string
	Name           string
	Description    string
	Classification string
	SystemPrompt   string
	ResponseField  string
}

// copyTemplateAgents copies each CURRENT collective template (ADR-0095) into
// the new partner's workspace as a partner-owned agent: fresh UUID, the
// template's name / description / classification / system_prompt /
// response_field as they stand right now, plus the template's ACLs (so the
// demo's open/denied posture carries). The copy holds no link back to the
// template — copy-on-create only, never synced. Returns how many copies were
// made so the caller can report it.
func copyTemplateAgents(ctx context.Context, tx pgx.Tx, collectiveID, partnerID, workspaceID string) (int, error) {
	rows, err := tx.Query(ctx, `
		SELECT id::text, name, COALESCE(description, ''), classification, system_prompt, response_field
		FROM agents
		WHERE collective_id = $1 AND owner_scope = 'collective' AND is_template AND withdrawn_at IS NULL
		ORDER BY name
	`, collectiveID)
	if err != nil {
		return 0, fmt.Errorf("list templates: %w", err)
	}
	var templates []templateAgent
	for rows.Next() {
		var t templateAgent
		if err := rows.Scan(&t.ID, &t.Name, &t.Description, &t.Classification, &t.SystemPrompt, &t.ResponseField); err != nil {
			rows.Close()
			return 0, fmt.Errorf("scan template: %w", err)
		}
		templates = append(templates, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	for _, t := range templates {
		var copyID string
		if err := tx.QueryRow(ctx, `
			INSERT INTO agents (collective_id, workspace_id, owner_partner, name, description, classification, system_prompt, response_field)
			VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6, $7, $8)
			RETURNING id::text
		`, collectiveID, workspaceID, partnerID, t.Name, t.Description, t.Classification, t.SystemPrompt, t.ResponseField).Scan(&copyID); err != nil {
			return 0, fmt.Errorf("copy template %s: %w", t.Name, err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO agent_acls (collective_id, agent_id, subject, level)
			SELECT collective_id, $1, subject, level FROM agent_acls WHERE agent_id = $2
		`, copyID, t.ID); err != nil {
			return 0, fmt.Errorf("copy template %s acls: %w", t.Name, err)
		}
	}
	return len(templates), nil
}

// VerifyPartner confirms the partner row and the workspace.owner grant exist —
// the DB half of direct mode's verify-after. Returns an error naming whichever
// piece is missing.
func (s *store) VerifyPartner(ctx context.Context, collectiveID, partnerID string, collectiveAdmin bool) error {
	var hasPartner, hasGrant bool
	if err := s.pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM partners WHERE collective_id=$1 AND id=$2)`,
		collectiveID, partnerID).Scan(&hasPartner); err != nil {
		return err
	}
	if !hasPartner {
		return fmt.Errorf("partners row %s not found after provisioning", partnerID)
	}
	if err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(
		  SELECT 1 FROM role_assignments ra
		  JOIN roles r ON r.id = ra.role_id
		  WHERE ra.partner_id=$1 AND r.slug='workspace.owner' AND r.collective_id IS NULL
		    AND ra.scope_type='workspace')
	`, partnerID).Scan(&hasGrant); err != nil {
		return err
	}
	if !hasGrant {
		return fmt.Errorf("workspace.owner grant for %s not found after provisioning", partnerID)
	}
	var hasMember bool
	if err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(
		  SELECT 1 FROM role_assignments ra
		  JOIN roles r ON r.id = ra.role_id
		  WHERE ra.partner_id=$1 AND r.slug='collective.member' AND r.collective_id IS NULL
		    AND ra.scope_type='collective' AND ra.scope_id=$2)
	`, partnerID, collectiveID).Scan(&hasMember); err != nil {
		return err
	}
	if !hasMember {
		return fmt.Errorf("collective.member grant for %s not found after provisioning", partnerID)
	}
	if collectiveAdmin {
		var hasAdmin bool
		if err := s.pool.QueryRow(ctx, `
			SELECT EXISTS(
			  SELECT 1 FROM role_assignments ra
			  JOIN roles r ON r.id = ra.role_id
			  WHERE ra.partner_id=$1 AND r.slug='collective.admin' AND r.collective_id IS NULL
			    AND ra.scope_type='collective' AND ra.scope_id=$2)
		`, partnerID, collectiveID).Scan(&hasAdmin); err != nil {
			return err
		}
		if !hasAdmin {
			return fmt.Errorf("collective.admin grant for %s not found after provisioning", partnerID)
		}
	}
	return nil
}

// constitutionalAgentNames are the platform's collective-owned, NON-template
// agents (ADR-0094) — one shared instance per collective that Partners use but
// only collective admins edit. Their NAMES are the contract: the gateway
// dispatches their canned probe/invoke paths by name
// (services/gateway/agent_invoke.go), so a fresh collective is only whole when
// all three exist. SeedCollectiveAgents copies them — and the is_template demo
// pair — generically from c0; this list is the verify-after guarantee, not a
// content source.
var constitutionalAgentNames = []string{"agent-builder", "concierge", "onboarding-guide"}

// collectiveRow is what UpsertCollective / GetCollective report.
type collectiveRow struct {
	ID       string
	Slug     string
	Name     string
	Hostname *string
	Channel  *string
}

// UpsertCollective inserts the collectives row, or reconciles an existing one's
// name + hostname + channel to the declared values. converge runs every deploy
// and a collective's hostname is installation-specific (derived from the box's
// domain), so an existing row — c0's, born with a NULL hostname — must be able
// to GET its hostname rather than stay unrouteable forever. channel follows the
// same reconcile-but-don't-null pattern (ADR-0169): this box's own
// COLLECTIVE_CHANNEL is authoritative for every collective converge touches,
// but an empty value never nulls an existing one. Returns whether this call
// INSERTED the row (xmax = 0 on a fresh insert; non-zero on an update) so the
// caller's messaging stays honest.
func (s *store) UpsertCollective(ctx context.Context, id, slug, name, hostname, channel string) (bool, error) {
	var inserted bool
	if err := s.pool.QueryRow(ctx, `
		INSERT INTO collectives (id, slug, name, hostname, channel)
		VALUES ($1, $2, $3, NULLIF($4, ''), NULLIF($5, ''))
		ON CONFLICT (slug) DO UPDATE SET
			name     = EXCLUDED.name,
			hostname = COALESCE(EXCLUDED.hostname, collectives.hostname),
			channel  = COALESCE(EXCLUDED.channel, collectives.channel)
		RETURNING (xmax = 0)
	`, id, slug, name, hostname, channel).Scan(&inserted); err != nil {
		return false, fmt.Errorf("upsert collective: %w", err)
	}
	return inserted, nil
}

// SeedEvalRunner inserts the collective's agent-eval-runner Partner, the same
// row c0's migration (20260706120000_agent_evals) creates: an ordinary member
// with no network_membership. An eval run no longer asks as it (ADR-0177 §4).
// Idempotent on (collective_id, username); created reports a fresh insert.
func (s *store) SeedEvalRunner(ctx context.Context, collectiveID string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO partners (collective_id, username, display_name)
		VALUES ($1::uuid, 'agent-eval-runner', 'Agent Eval Runner (system)')
		ON CONFLICT (collective_id, username) DO NOTHING
	`, collectiveID)
	if err != nil {
		return false, fmt.Errorf("seed agent-eval-runner: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// GetCollective returns the collectives row by slug — the verify-after read.
func (s *store) GetCollective(ctx context.Context, slug string) (collectiveRow, error) {
	var row collectiveRow
	if err := s.pool.QueryRow(ctx, `
		SELECT id::text, slug, name, hostname, channel
		FROM collectives WHERE slug = $1
	`, slug).Scan(&row.ID, &row.Slug, &row.Name, &row.Hostname, &row.Channel); err != nil {
		return collectiveRow{}, fmt.Errorf("read collective %q: %w", slug, err)
	}
	return row, nil
}

// SeedCollectiveAgents births a new collective with the full set of
// collective-owned agents (ADR-0094) defined in c0, the reference collective:
// the constitutional trio (concierge, agent-builder, onboarding-guide —
// is_template=false, one shared instance per collective) AND the demo template
// pair (tell-me-a-joke, tell-me-a-secret — is_template=true, copied into each
// partner's workspace at birth). Each is copied with a FRESH UUID, preserving
// name / description / classification / system_prompt / response_field /
// is_template and its ACLs; owner_partner and workspace_id stay NULL (the
// collective scope) and any c0-local plugin link is dropped. Idempotent by
// (collective_id, name) on the ADR-0094 partial unique index; ACLs are written
// only for rows this run actually inserted, so a re-run never duplicates or
// clobbers a posture an admin has since edited. One transaction. Seeding c0
// into itself is a no-op (every row conflicts).
func (s *store) SeedCollectiveAgents(ctx context.Context, collectiveID string) (seeded, kept []string, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// ADR-0134: collective agents now live in the collective workspace — resolve
	// it so the inserts can set workspace_id (the relaxed ownership CHECK requires
	// it). ProvisionCollectiveWorkspace runs first in runProvisionCollective, so
	// the row is guaranteed present; a missing row means the order was broken.
	var collectiveWsID string
	if err := tx.QueryRow(ctx, `
		SELECT id::text FROM workspaces
		WHERE collective_id = $1 AND slug = $2 AND owner_scope = 'collective'
	`, collectiveID, reservedCollectiveSlug).Scan(&collectiveWsID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, fmt.Errorf("collective workspace not found for %s — ProvisionCollectiveWorkspace must run before SeedCollectiveAgents", collectiveID)
		}
		return nil, nil, fmt.Errorf("resolve collective workspace: %w", err)
	}

	// c0's collective-owned set is the seed source. Read it whole and close the
	// cursor before issuing the copies — one active query per tx.
	rows, err := tx.Query(ctx, `
		SELECT id::text, name, COALESCE(description, ''), classification,
		       COALESCE(system_prompt, ''), COALESCE(response_field, ''), is_template
		FROM agents
		WHERE collective_id = $1 AND owner_scope = 'collective' AND withdrawn_at IS NULL
		ORDER BY name
	`, defaultCollectiveID)
	if err != nil {
		return nil, nil, fmt.Errorf("read c0 collective agents: %w", err)
	}
	type srcAgent struct {
		ID, Name, Description, Classification, SystemPrompt, ResponseField string
		IsTemplate                                                         bool
	}
	var sources []srcAgent
	for rows.Next() {
		var a srcAgent
		if err := rows.Scan(&a.ID, &a.Name, &a.Description, &a.Classification, &a.SystemPrompt, &a.ResponseField, &a.IsTemplate); err != nil {
			rows.Close()
			return nil, nil, fmt.Errorf("scan c0 collective agent: %w", err)
		}
		sources = append(sources, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	for _, a := range sources {
		var copyID string
		err := tx.QueryRow(ctx, `
			INSERT INTO agents (collective_id, workspace_id, name, description, classification, system_prompt, response_field, owner_scope, is_template)
			VALUES ($1, $2, $3, NULLIF($4, ''), $5, NULLIF($6, ''), $7, 'collective', $8)
			ON CONFLICT (collective_id, name) WHERE owner_scope = 'collective' DO NOTHING
			RETURNING id::text
		`, collectiveID, collectiveWsID, a.Name, a.Description, a.Classification, a.SystemPrompt, a.ResponseField, a.IsTemplate).Scan(&copyID)
		if errors.Is(err, pgx.ErrNoRows) {
			kept = append(kept, a.Name)
			continue
		}
		if err != nil {
			return nil, nil, fmt.Errorf("seed collective agent %s: %w", a.Name, err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO agent_acls (collective_id, agent_id, subject, level)
			SELECT $1, $2, subject, level FROM agent_acls WHERE agent_id = $3
		`, collectiveID, copyID, a.ID); err != nil {
			return nil, nil, fmt.Errorf("seed collective agent %s acls: %w", a.Name, err)
		}
		seeded = append(seeded, a.Name)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return seeded, kept, nil
}

// collectiveAgentRow is one collective-owned agent + its template flag + ACL
// posture, for the provision-collective verify-after report.
type collectiveAgentRow struct {
	ID         string
	Name       string
	IsTemplate bool
	ACLs       string // "open=full" / "open=denied" (comma-joined if several)
}

// ListCollectiveAgents returns the collective's current collective-owned agents
// (constitutional and template alike) with each one's template flag + ACL
// posture — the verify-after read for SeedCollectiveAgents.
func (s *store) ListCollectiveAgents(ctx context.Context, collectiveID string) ([]collectiveAgentRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT a.id::text, a.name, a.is_template,
		       COALESCE(string_agg(aa.subject || '=' || aa.level, ', ' ORDER BY aa.subject), '(no ACLs)')
		FROM agents a
		LEFT JOIN agent_acls aa ON aa.agent_id = a.id
		WHERE a.collective_id = $1 AND a.owner_scope = 'collective'
		  AND a.withdrawn_at IS NULL
		GROUP BY a.id, a.name, a.is_template
		ORDER BY a.name
	`, collectiveID)
	if err != nil {
		return nil, fmt.Errorf("list collective agents: %w", err)
	}
	defer rows.Close()
	var out []collectiveAgentRow
	for rows.Next() {
		var a collectiveAgentRow
		if err := rows.Scan(&a.ID, &a.Name, &a.IsTemplate, &a.ACLs); err != nil {
			return nil, fmt.Errorf("scan collective agent: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// FirstAdminPartner returns the partner_id of the first collective.admin in
// the collective, or ("", nil) if none exists yet.
func (s *store) FirstAdminPartner(ctx context.Context, collectiveID string) (string, error) {
	var adminID string
	err := s.pool.QueryRow(ctx, `
		SELECT ra.partner_id::text
		FROM role_assignments ra
		JOIN roles r ON r.id = ra.role_id
		WHERE r.slug = 'collective.admin' AND r.collective_id IS NULL
		  AND ra.scope_type = 'collective' AND ra.scope_id = $1::uuid
		LIMIT 1
	`, collectiveID).Scan(&adminID)
	if err != nil {
		return "", nil // no admin yet — caller handles gracefully
	}
	return adminID, nil
}

// EnsureMOTDForum creates the collective's MOTD forum if motd_forum_id is not yet
// set, writes the pointer back, and returns the forum id. Idempotent: if
// motd_forum_id is already set the existing value is returned unchanged.
// adminPartnerID becomes the forum's created_by (and gets channel.owner).
func (s *store) EnsureMOTDForum(ctx context.Context, collectiveID, adminPartnerID string) (string, bool, error) {
	// Check whether the collective already has a MOTD forum.
	var existing *string
	if err := s.pool.QueryRow(ctx,
		`SELECT motd_forum_id::text FROM collectives WHERE id = $1`,
		collectiveID).Scan(&existing); err != nil {
		return "", false, fmt.Errorf("read motd_forum_id: %w", err)
	}
	if existing != nil && *existing != "" {
		return *existing, false, nil
	}

	// Create the forum and set the pointer in one transaction.
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var forumID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO forums
			(collective_id, scope_type, scope_id, slug, name, description,
			 discussions_restricted, is_announcement, created_by)
		VALUES ($1, 'collective', $1, 'announcements', 'Announcements',
		        'Platform release notes and system announcements.',
		        true, true, $2)
		ON CONFLICT (collective_id, scope_type, scope_id, slug) DO UPDATE
			SET name = EXCLUDED.name
		RETURNING id::text
	`, collectiveID, adminPartnerID).Scan(&forumID); err != nil {
		return "", false, fmt.Errorf("insert motd forum: %w", err)
	}

	// Grant channel.owner to the admin so they can manage the forum.
	if _, err := tx.Exec(ctx, `
		INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id)
		SELECT $1, r.id, 'channel', $2, $3
		FROM roles r WHERE r.slug = 'channel.owner' AND r.collective_id IS NULL
		ON CONFLICT DO NOTHING
	`, adminPartnerID, forumID, collectiveID); err != nil {
		return "", false, fmt.Errorf("grant channel.owner for motd forum: %w", err)
	}

	if _, err := tx.Exec(ctx,
		`UPDATE collectives SET motd_forum_id = $1 WHERE id = $2`,
		forumID, collectiveID); err != nil {
		return "", false, fmt.Errorf("set motd_forum_id: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return "", false, err
	}
	return forumID, true, nil
}

// DeletePartner removes the partner + their workspace + grants — used to roll
// back a half-create and by the live-test cleanup. Best-effort cascade in one
// transaction; the role_assignments and workspace go first (FK children).
func (s *store) DeletePartner(ctx context.Context, collectiveID, partnerID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM role_assignments WHERE partner_id=$1`, partnerID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM workspaces WHERE collective_id=$1
		  AND slug=(SELECT username FROM partners WHERE id=$2)
	`, collectiveID, partnerID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM partners WHERE collective_id=$1 AND id=$2`, collectiveID, partnerID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// GrantPlatformModelAdmin grants the role to the Partner username of the
// collective slug, with its audit row (ADR-0164) in the same transaction. It
// reports false when the account already held the role.
func (s *store) GrantPlatformModelAdmin(ctx context.Context, slug, username string) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var collectiveID, partnerID string
	err = tx.QueryRow(ctx, `
		SELECT c.id::text, p.id::text
		FROM partners p
		JOIN collectives c ON c.id = p.collective_id
		WHERE c.slug = $1 AND p.username = $2
	`, slug, username).Scan(&collectiveID, &partnerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("no partner %q in collective %q — nothing granted", username, slug)
	}
	if err != nil {
		return false, fmt.Errorf("look up partner: %w", err)
	}

	tag, err := tx.Exec(ctx, `
		INSERT INTO platform_model_admins (collective_id, partner_id, granted_by)
		VALUES ($1, $2, 'operator')
		ON CONFLICT (collective_id, partner_id) DO NOTHING
	`, collectiveID, partnerID)
	if err != nil {
		return false, fmt.Errorf("grant: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO platform_model_audit (actor, action, target, after_state)
		VALUES ('operator', 'grant_admin', $1,
		        jsonb_build_object('admin', true, 'collective_id', $2::text, 'partner_id', $3::text))
	`, username, collectiveID, partnerID); err != nil {
		return false, fmt.Errorf("audit: %w", err)
	}
	return true, tx.Commit(ctx)
}
