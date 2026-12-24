package main

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/skills"
)

// pluginRow holds the data needed to assemble a YNH bundle.
type pluginRow struct {
	ID             string
	Name           string
	Description    string
	Version        string
	PrimaryAgentID *string
}

type agentRow struct {
	// HiddenAt is set only by GetAgentBundleAgents, for a hidden agent.
	HiddenAt     string          `json:"hidden_at,omitempty"`
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Slug         string          `json:"slug"`
	SystemPrompt string          `json:"system_prompt,omitempty"`
	Frontmatter  json.RawMessage `json:"frontmatter,omitempty"`
	// Description is what the owner typed about the agent. Empty on rows from
	// queries that don't select it.
	Description string `json:"description,omitempty"`
}

type skillRow struct {
	ID            string
	Name          string
	BodyEncrypted []byte
	BodyIV        []byte
	Frontmatter   json.RawMessage
	// RuntimeMode is the CHOSEN injection mode (ADR-0138): 'sovereign' | 'native'.
	// Empty on rows from queries that don't select it.
	RuntimeMode string
	// EvalsJSON is the skill's authored eval cases (ADR-0140), unencrypted JSONB.
	// nil when the skill has no evals — the bundle then ships no evals/evals.json.
	EvalsJSON json.RawMessage
}

// externalImportRow is one skill_external_imports row (ADR-0152, drift
// columns ADR-0181 §Slice 2) — the provenance a re-import re-fetches from and
// a detail view renders loudly, plus the current upstream-drift state.
type externalImportRow struct {
	SkillID         string
	SourceURL       string
	SourceRef       string
	ResolvedCommit  string
	SkillPath       string
	ImportedAt      string // RFC3339
	LastCheckedAt   *time.Time
	DriftCommit     string // '' = no known drift
	DriftDetectedAt *time.Time
}

// scanFindingSummary is one flattened adapter finding from the scan that
// rejected an import — "what failed" in the terms ADR-0152/0161 already use
// elsewhere (adapter + message + severity), never a bare "rejected".
type scanFindingSummary struct {
	Adapter  string `json:"adapter"`
	Message  string `json:"message"`
	Severity string `json:"severity"`
}

// agentSkillRow holds the skill data as seen from an agent's perspective,
// including the enabled flag from agent_skills.
type agentSkillRow struct {
	ID          string
	Name        string
	Frontmatter json.RawMessage
	Enabled     bool
}

// workspaceSkillRow holds skill data with plugin membership context.
type workspaceSkillRow struct {
	skillRow
	PluginID   string
	PluginName string
	// Listed is the marketplace opt-in flag (ADR-0133 §4, S8) — true when the
	// skill's listed_at is set.
	Listed bool
}

// skillAgentStatusRow is an agent's relationship to a specific skill.
type skillAgentStatusRow struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

// pluginAgentSkillRow is one enabled skill contributed by one of a plugin's
// agents. Drives the read-only "Skills from agents" view on the plugin page —
// these ship in the bundle but are edited on the agent, not the plugin.
type pluginAgentSkillRow struct {
	SkillID     string          `json:"skill_id"`
	SkillName   string          `json:"skill_name"`
	AgentID     string          `json:"agent_id"`
	AgentName   string          `json:"agent_name"`
	Frontmatter json.RawMessage `json:"frontmatter"`
}

type pluginStore interface {
	// GetWorkspacePlugin returns the plugin with this id in this workspace, and
	// pgx.ErrNoRows when the workspace has none.
	GetWorkspacePlugin(ctx context.Context, workspaceID, pluginID string) (pluginRow, error)

	// ListPluginAgents returns the agents in the plugin's bundle, primary agent
	// first: those linked to the plugin and neither withdrawn nor hidden.
	ListPluginAgents(ctx context.Context, pluginID string) ([]agentRow, error)

	// ListEnabledSkillsForAgent returns all enabled skills for an agent, in order.
	ListEnabledSkillsForAgent(ctx context.Context, agentID string) ([]skillRow, error)

	// GetWorkspaceID returns the workspace UUID for a given workspace slug + collective.
	GetWorkspaceID(ctx context.Context, collectiveID, slug string) (string, error)

	// --- CRUD (Slice 11) ---

	// CreatePlugin creates a new plugin in the given workspace.
	CreatePlugin(ctx context.Context, collectiveID, workspaceID, name, description, version string) (pluginRow, error)

	// ListPluginsForWorkspace returns all plugins in a workspace.
	ListPluginsForWorkspace(ctx context.Context, workspaceID string) ([]pluginRow, error)

	// GetPluginWorkspaceID returns the workspace_id for a plugin (used for skill encryption key lookup).
	GetPluginWorkspaceID(ctx context.Context, pluginID string) (string, error)

	// GetPluginWorkspaceIDForSkill returns the workspace_id for a skill (now direct on skills table).
	GetPluginWorkspaceIDForSkill(ctx context.Context, skillID string) (string, error)

	// CreateSkill creates a new workspace-scoped skill, storing the pre-encrypted
	// body. runtimeMode is the chosen injection mode (ADR-0138); "" defaults to
	// 'sovereign' via the column default.
	CreateSkill(ctx context.Context, workspaceID, collectiveID, name string, frontmatter json.RawMessage, bodyEncrypted, bodyIV []byte, runtimeMode string) (skillRow, error)

	// ListSkillsForPlugin returns all skills for a plugin via plugin_skills junction.
	ListSkillsForPlugin(ctx context.Context, pluginID string) ([]skillRow, error)

	// ListSkillsForPluginWithBody is ListSkillsForPlugin plus the encrypted body —
	// the extra plugin_skills that ship in the bundle alongside agent skills.
	ListSkillsForPluginWithBody(ctx context.Context, pluginID string) ([]skillRow, error)

	// ListAgentSkillsForPlugin returns every enabled skill of the bundle's agents
	// (primary first), one row per agent/skill. Read-only context for the UI.
	ListAgentSkillsForPlugin(ctx context.Context, pluginID string) ([]pluginAgentSkillRow, error)

	// AddSkillToPlugin links a skill to a plugin via the junction table.
	AddSkillToPlugin(ctx context.Context, pluginID, skillID string) error

	// SetSkillImportProvenance stamps a freshly-copied skill (marketplace
	// install, ADR-0133 §4/S8) with a display-only "installed from X, was
	// graded Y at import" badge — never a live link back to the source.
	SetSkillImportProvenance(ctx context.Context, skillID, sourceSkillID, importedGrade string) error

	// RemoveSkillFromPlugin removes a skill-plugin link. Returns rows affected.
	RemoveSkillFromPlugin(ctx context.Context, pluginID, skillID string) (int64, error)

	// ListWorkspaceSkills returns all skills in a workspace with their plugin membership.
	ListWorkspaceSkills(ctx context.Context, collectiveID, workspaceSlug string) ([]workspaceSkillRow, error)

	// AttachSkillToAgent inserts an agent_skills row (enabled=true), or
	// re-enables it. Reports false, writing nothing, unless the skill is usable
	// and belongs to the agent's workspace and collective.
	AttachSkillToAgent(ctx context.Context, agentID, skillID string) (bool, error)

	// DetachSkillFromAgent removes the agent_skills row. Returns rows affected.
	DetachSkillFromAgent(ctx context.Context, agentID, skillID string) (int64, error)

	// --- Slice 6 additions ---

	// GetPlugin returns the plugin row for a given plugin ID.
	GetPlugin(ctx context.Context, pluginID string) (pluginRow, error)

	// UpdatePlugin updates the plugin's name, description, and version.
	UpdatePlugin(ctx context.Context, pluginID, name, description, version string) error

	// SetPrimaryAgent sets the primary_agent_id for a plugin.
	SetPrimaryAgent(ctx context.Context, pluginID, agentID string) error

	// GetSkillWithBody returns the full skill row including body_encrypted and body_iv.
	GetSkillWithBody(ctx context.Context, skillID string) (skillRow, error)

	// SkillGrade returns the skill's earned Medallion rung (ADR-0138), derived
	// LIVE from skill_evals (the highest rung with a passing eval). Empty string
	// = Ungraded. No denormalised column — the grade is always read fresh.
	SkillGrade(ctx context.Context, skillID string) (string, error)

	// SkillLifecycle returns grade + shield together with a `stale` flag on
	// each (ADR-0148 §1/§3) — first-class skill state, not a bare string a
	// caller has to separately infer trust in. Staleness never hides or
	// downgrades the badge; it flags that the passing/clean row backing it
	// predates the skill's current content.
	SkillLifecycle(ctx context.Context, skillID string) (SkillLifecycle, error)

	// MarkSkillScanning flips a freshly-inserted skill from the column
	// default 'native' to 'scanning' (ADR-0149 §3) — called immediately after
	// CreateSkill, before the skill id is ever returned to a caller, so an
	// external import is never visible as a usable skill even momentarily.
	MarkSkillScanning(ctx context.Context, skillID string) error

	// RecordExternalImport persists the provenance of one external git import
	// (ADR-0152 §4) — display-only, never a live link the runtime resolves
	// through, matching ADR-0147's imported_from_skill_id precedent. Upserts on
	// skill_id: a fresh import inserts the first row, a re-import (ADR-0152
	// honesty amendment) overwrites it with the newly-resolved commit/ref/time,
	// since a skill has exactly one current origin, not a history of them.
	RecordExternalImport(ctx context.Context, skillID, sourceURL, sourceRef, resolvedCommit, skillPath, importedBy string) error

	// GetExternalImport returns the import provenance for a skill, if it has
	// any — the source a re-import re-fetches from and a detail view renders
	// loudly. ok=false for a natively-authored skill.
	GetExternalImport(ctx context.Context, skillID string) (row externalImportRow, ok bool, err error)

	// Drift-detection store seam (ADR-0181 §Slice 2) — see driftStore in
	// skill_drift.go for the per-method contracts.
	ListDriftDueImports(ctx context.Context, floor time.Duration, limit int) ([]driftDueRow, error)
	RecordDriftCheck(ctx context.Context, skillID, observedHash string) (isNewDrift bool, err error)
	TouchDriftCheck(ctx context.Context, skillID string) error

	// Shadow-scan staging store seam (ADR-0181 §Slice 3) — see
	// shadowStageStore in skill_shadow_stage.go for the per-method contracts.
	// candidateEvals (ADR-0181 §Slice 4) is nil when the source repo shipped
	// no usable evals/evals.json — never an error, just nothing to stage.
	StageCandidateContent(ctx context.Context, skillID string, frontmatter []byte, bodyCT, bodyIV []byte, candidateEvals json.RawMessage) error
	StageStaticFailure(ctx context.Context, skillID, collectiveID, candidateCommit, findingSummary string) error

	// SetSkillEvalsJSONIfEmpty writes evals (ADR-0181 §Slice 4's foreign-suite
	// interop) only when the skill currently has none — never clobbers a
	// Partner's own authored/edited evals. No-op, no error, if the skill
	// already has evals_json set.
	SetSkillEvalsJSONIfEmpty(ctx context.Context, skillID string, evalsJSON json.RawMessage) error

	// TryPromoteShadowCandidate attempts the ADR-0181 §Slice 3 promotion path:
	// install a still-valid clean shadow candidate onto the live skill without
	// re-fetching or re-scanning. promoted=false (no error) means there is
	// nothing eligible to promote (no candidate, not yet resolved, or the
	// scan's verdict wasn't clean) — the caller falls back to a full reimport.
	TryPromoteShadowCandidate(ctx context.Context, skillID string) (name string, frontmatter json.RawMessage, promoted bool, err error)

	// GetRejectionFindings returns the findings from the scan that most
	// recently flipped this skill to import_status='rejected' — the concrete
	// "which finding failed" a rejected import's surface must name (ADR-0152
	// honesty amendment), never a bare "rejected" with no reason. Empty slice,
	// nil error for a skill that was never rejected.
	GetRejectionFindings(ctx context.Context, skillID string) ([]scanFindingSummary, error)

	// GetSkillImportStatus returns the skills.import_status column
	// ('native'|'scanning'|'active'|'rejected') for the detail view's
	// provenance/rejection rendering.
	GetSkillImportStatus(ctx context.Context, skillID string) (string, error)

	// UpdateSkill updates a skill's name, frontmatter, encrypted body, and chosen
	// runtime mode (ADR-0138).
	UpdateSkill(ctx context.Context, skillID, name string, frontmatter json.RawMessage, bodyEncrypted, bodyIV []byte, runtimeMode string) error

	// DeleteSkill removes a skill. Returns rows affected.
	DeleteSkill(ctx context.Context, skillID string) (int64, error)

	// ListAgentSkills returns all workspace skills with enabled status for this agent.
	ListAgentSkills(ctx context.Context, agentID, workspaceID string) ([]agentSkillRow, error)

	// ToggleAgentSkill updates the enabled flag for an agent_skill row.
	// Returns rows affected (0 = not found).
	ToggleAgentSkill(ctx context.Context, agentID, skillID string, enabled bool) (int64, error)

	// EnsureAgentPlugin returns the plugin ID for the agent's plugin, creating one
	// (named after the agent) if the agent has no plugin yet. Also sets agents.plugin_id
	// and plugins.primary_agent_id on creation.
	EnsureAgentPlugin(ctx context.Context, collectiveID, workspaceID, agentID string) (string, error)

	// GetAgentBundleAgents returns all OTHER agents in the same plugin as agentID,
	// without withdrawn ones. A hidden one is listed, with HiddenAt set, so that
	// it can still be removed; the bundle does not hold it (see ListPluginAgents).
	// Returns empty slice if the agent has no plugin.
	GetAgentBundleAgents(ctx context.Context, agentID string) ([]agentRow, error)

	// GetWorkspaceAgentsForSkill returns all agents in the skill's workspace
	// with their enabled status for the given skill.
	GetWorkspaceAgentsForSkill(ctx context.Context, skillID, cid string) ([]skillAgentStatusRow, error)

	// SetAgentPlugin sets the plugin_id on an agent (joining it to a bundle).
	// Pass empty string to remove from bundle.
	SetAgentPlugin(ctx context.Context, agentID, pluginID string) (bool, error)

	// DetachAgentFromBundle takes otherID out of the plugin it shares with
	// agentID. Reports false when the two do not share one.
	DetachAgentFromBundle(ctx context.Context, agentID, otherID string) (bool, error)
}

type pgxPluginStore struct{ pool *pgxpool.Pool }

func (s pgxPluginStore) GetWorkspacePlugin(ctx context.Context, workspaceID, pluginID string) (pluginRow, error) {
	var p pluginRow
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, name, description, version, primary_agent_id::text
		FROM plugins WHERE id = $1 AND workspace_id = $2`,
		pluginID, workspaceID,
	).Scan(&p.ID, &p.Name, &p.Description, &p.Version, &p.PrimaryAgentID)
	return p, err
}

func (s pgxPluginStore) ListPluginAgents(ctx context.Context, pluginID string) ([]agentRow, error) {
	// Primary agent first (NULL primary_agent_id puts them last via CASE).
	rows, err := s.pool.Query(ctx, `
		SELECT a.id::text, a.name,
		       lower(regexp_replace(a.name, '[^a-zA-Z0-9]+', '-', 'g')) AS slug,
		       coalesce(a.system_prompt, '') AS system_prompt,
		       coalesce(a.frontmatter, '{}') AS frontmatter,
		       coalesce(a.description, '') AS description
		FROM agents a
		JOIN plugins pl ON pl.id = a.plugin_id
		WHERE a.plugin_id = $1 AND a.workspace_id = pl.workspace_id
		  AND a.withdrawn_at IS NULL AND a.hidden_at IS NULL
		ORDER BY CASE WHEN a.id = pl.primary_agent_id THEN 0 ELSE 1 END, a.created_at`,
		pluginID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []agentRow
	for rows.Next() {
		var a agentRow
		if err := rows.Scan(&a.ID, &a.Name, &a.Slug, &a.SystemPrompt, &a.Frontmatter, &a.Description); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s pgxPluginStore) ListEnabledSkillsForAgent(ctx context.Context, agentID string) ([]skillRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT sk.id::text, sk.name, sk.body_encrypted, sk.body_iv,
		       coalesce(sk.frontmatter, '{}') AS frontmatter, sk.evals_json
		FROM skills sk
		JOIN agent_skills ags ON ags.skill_id = sk.id
		JOIN agents a ON a.id = ags.agent_id AND a.workspace_id = sk.workspace_id
		WHERE ags.agent_id = $1 AND ags.enabled = true
		  AND sk.import_status IN ('native', 'active')
		ORDER BY sk.name`,
		agentID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []skillRow
	for rows.Next() {
		var sk skillRow
		if err := rows.Scan(&sk.ID, &sk.Name, &sk.BodyEncrypted, &sk.BodyIV, &sk.Frontmatter, &sk.EvalsJSON); err != nil {
			return nil, err
		}
		out = append(out, sk)
	}
	return out, rows.Err()
}

func (s pgxPluginStore) GetWorkspaceID(ctx context.Context, collectiveID, slug string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx,
		`SELECT id::text FROM workspaces WHERE collective_id = $1 AND slug = $2`,
		collectiveID, slug,
	).Scan(&id)
	return id, err
}

func (s pgxPluginStore) CreatePlugin(ctx context.Context, collectiveID, workspaceID, name, description, version string) (pluginRow, error) {
	var p pluginRow
	err := s.pool.QueryRow(ctx, `
		INSERT INTO plugins (collective_id, workspace_id, name, description, version)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id::text, name, description, version, primary_agent_id::text`,
		collectiveID, workspaceID, name, description, version,
	).Scan(&p.ID, &p.Name, &p.Description, &p.Version, &p.PrimaryAgentID)
	return p, err
}

func (s pgxPluginStore) ListPluginsForWorkspace(ctx context.Context, workspaceID string) ([]pluginRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, name, description, version, primary_agent_id::text
		FROM plugins WHERE workspace_id = $1 ORDER BY name`,
		workspaceID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pluginRow
	for rows.Next() {
		var p pluginRow
		if err := rows.Scan(&p.ID, &p.Name, &p.Description, &p.Version, &p.PrimaryAgentID); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s pgxPluginStore) GetPluginWorkspaceID(ctx context.Context, pluginID string) (string, error) {
	var wsID string
	err := s.pool.QueryRow(ctx,
		`SELECT workspace_id::text FROM plugins WHERE id = $1`, pluginID,
	).Scan(&wsID)
	return wsID, err
}

func (s pgxPluginStore) GetPluginWorkspaceIDForSkill(ctx context.Context, skillID string) (string, error) {
	var wsID string
	err := s.pool.QueryRow(ctx,
		`SELECT workspace_id::text FROM skills WHERE id = $1`, skillID,
	).Scan(&wsID)
	return wsID, err
}

func (s pgxPluginStore) CreateSkill(ctx context.Context, workspaceID, collectiveID, name string, frontmatter json.RawMessage, bodyEncrypted, bodyIV []byte, runtimeMode string) (skillRow, error) {
	if runtimeMode == "" {
		runtimeMode = "sovereign"
	}
	var sk skillRow
	err := s.pool.QueryRow(ctx, `
		INSERT INTO skills (workspace_id, collective_id, name, frontmatter, body_encrypted, body_iv, runtime_mode)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id::text, name, frontmatter, runtime_mode`,
		workspaceID, collectiveID, name, frontmatter, bodyEncrypted, bodyIV, runtimeMode,
	).Scan(&sk.ID, &sk.Name, &sk.Frontmatter, &sk.RuntimeMode)
	return sk, err
}

func (s pgxPluginStore) ListSkillsForPlugin(ctx context.Context, pluginID string) ([]skillRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT sk.id::text, sk.name, coalesce(sk.frontmatter, '{}')
		FROM skills sk
		JOIN plugin_skills psk ON psk.skill_id = sk.id
		JOIN plugins pl ON pl.id = psk.plugin_id AND pl.workspace_id = sk.workspace_id
		WHERE psk.plugin_id = $1
		  AND sk.import_status IN ('native', 'active')
		ORDER BY sk.name`,
		pluginID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []skillRow
	for rows.Next() {
		var sk skillRow
		if err := rows.Scan(&sk.ID, &sk.Name, &sk.Frontmatter); err != nil {
			return nil, err
		}
		out = append(out, sk)
	}
	return out, rows.Err()
}

// ListSkillsForPluginWithBody mirrors ListSkillsForPlugin but also returns the
// encrypted body + IV, so the extra plugin skills can be decrypted and rendered
// into SKILL.md at bundle-assembly time.
func (s pgxPluginStore) ListSkillsForPluginWithBody(ctx context.Context, pluginID string) ([]skillRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT sk.id::text, sk.name, sk.body_encrypted, sk.body_iv,
		       coalesce(sk.frontmatter, '{}') AS frontmatter, sk.evals_json
		FROM skills sk
		JOIN plugin_skills psk ON psk.skill_id = sk.id
		JOIN plugins pl ON pl.id = psk.plugin_id AND pl.workspace_id = sk.workspace_id
		WHERE psk.plugin_id = $1
		  AND sk.import_status IN ('native', 'active')
		ORDER BY sk.name`,
		pluginID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []skillRow
	for rows.Next() {
		var sk skillRow
		if err := rows.Scan(&sk.ID, &sk.Name, &sk.BodyEncrypted, &sk.BodyIV, &sk.Frontmatter, &sk.EvalsJSON); err != nil {
			return nil, err
		}
		out = append(out, sk)
	}
	return out, rows.Err()
}

// ListAgentSkillsForPlugin returns the enabled skills of every agent in the
// plugin's bundle (see ListPluginAgents), primary agent first then by name. One row per (agent, skill) so the
// UI can attribute each skill to its agent.
func (s pgxPluginStore) ListAgentSkillsForPlugin(ctx context.Context, pluginID string) ([]pluginAgentSkillRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT sk.id::text, sk.name, a.id::text, a.name,
		       coalesce(sk.frontmatter, '{}') AS frontmatter
		FROM agents a
		JOIN plugins pl ON pl.id = a.plugin_id
		JOIN agent_skills ags ON ags.agent_id = a.id AND ags.enabled = true
		JOIN skills sk ON sk.id = ags.skill_id AND sk.workspace_id = a.workspace_id
		WHERE a.plugin_id = $1 AND a.workspace_id = pl.workspace_id
		  AND a.withdrawn_at IS NULL AND a.hidden_at IS NULL
		  AND sk.import_status IN ('native', 'active')
		ORDER BY CASE WHEN a.id = pl.primary_agent_id THEN 0 ELSE 1 END,
		         a.name, sk.name`,
		pluginID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pluginAgentSkillRow
	for rows.Next() {
		var r pluginAgentSkillRow
		if err := rows.Scan(&r.SkillID, &r.SkillName, &r.AgentID, &r.AgentName, &r.Frontmatter); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s pgxPluginStore) AttachSkillToAgent(ctx context.Context, agentID, skillID string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO agent_skills (collective_id, agent_id, skill_id, enabled)
		SELECT a.collective_id, a.id, sk.id, true
		FROM agents a
		JOIN skills sk ON sk.collective_id = a.collective_id AND sk.workspace_id = a.workspace_id
		WHERE a.id = $1 AND sk.id = $2 AND sk.import_status IN ('native', 'active')
		ON CONFLICT (agent_id, skill_id) DO UPDATE SET enabled = true`,
		agentID, skillID,
	)
	return tag.RowsAffected() > 0, err
}

func (s pgxPluginStore) DetachSkillFromAgent(ctx context.Context, agentID, skillID string) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM agent_skills WHERE agent_id = $1 AND skill_id = $2`,
		agentID, skillID,
	)
	return tag.RowsAffected(), err
}

// --- Slice 6 implementations ------------------------------------------------

func (s pgxPluginStore) GetPlugin(ctx context.Context, pluginID string) (pluginRow, error) {
	var p pluginRow
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, name, description, version, primary_agent_id::text
		FROM plugins WHERE id = $1`,
		pluginID,
	).Scan(&p.ID, &p.Name, &p.Description, &p.Version, &p.PrimaryAgentID)
	return p, err
}

func (s pgxPluginStore) UpdatePlugin(ctx context.Context, pluginID, name, description, version string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE plugins SET name=$2, description=$3, version=$4 WHERE id=$1`,
		pluginID, name, description, version,
	)
	return err
}

func (s pgxPluginStore) SetPrimaryAgent(ctx context.Context, pluginID, agentID string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE plugins pl SET primary_agent_id = a.id
		FROM agents a
		WHERE pl.id = $1 AND a.id = $2 AND a.workspace_id = pl.workspace_id`,
		pluginID, agentID,
	)
	return err
}

func (s pgxPluginStore) SkillGrade(ctx context.Context, skillID string) (string, error) {
	// Gold requires EVERY currently-enrolled target model's most recent
	// non-skipped run to be passing (ADR-0146 §5) — a stronger claim than "any
	// one row passed": a skill watched against three models must not read Gold
	// while silently broken on two of them. Falls back to the highest rung
	// with a passing eval otherwise (silver > bronze); empty when none.
	var grade string
	err := s.pool.QueryRow(ctx, `
		SELECT CASE WHEN
		  EXISTS (SELECT 1 FROM skill_gold_targets WHERE skill_id = $1)
		  AND NOT EXISTS (
		        SELECT 1 FROM skill_gold_targets t
		        WHERE t.skill_id = $1
		          AND (SELECT status FROM skill_evals se
		               WHERE se.skill_id = $1 AND se.kind = 'gold'
		                 AND se.vendor = t.vendor AND se.model = t.model
		                 AND se.status IN ('passed', 'failed')
		               ORDER BY se.created_at DESC LIMIT 1) IS DISTINCT FROM 'passed'
		      )
		THEN 'gold'
		ELSE COALESCE(
		  (SELECT kind FROM skill_evals
		   WHERE skill_id = $1 AND status = 'passed' AND kind IN ('silver', 'bronze')
		   ORDER BY CASE kind WHEN 'silver' THEN 2 WHEN 'bronze' THEN 1 ELSE 0 END DESC,
		            created_at DESC
		   LIMIT 1), '')
		END`,
		skillID,
	).Scan(&grade)
	return grade, err
}

// SkillLifecycle is grade + shield with a staleness flag on each (ADR-0148
// §1/§3) — the first-class response shape a caller reads instead of a bare
// grade string with no way to know if it's still true of the skill today.
type SkillLifecycle struct {
	Grade            string `json:"grade"`
	GradeStale       bool   `json:"grade_stale"`
	GradeStaleReason string `json:"grade_stale_reason,omitempty"`
	Shield           string `json:"shield"`
	ShieldStale      bool   `json:"shield_stale"`
}

func (s pgxPluginStore) SkillLifecycle(ctx context.Context, skillID string) (SkillLifecycle, error) {
	var out SkillLifecycle
	grade, err := s.SkillGrade(ctx, skillID)
	if err != nil {
		return out, err
	}
	out.Grade = grade

	var bodyEnc, evalsJSON []byte
	var collectiveID string
	err = s.pool.QueryRow(ctx,
		`SELECT body_encrypted, COALESCE(evals_json, '{}'), collective_id::text FROM skills WHERE id = $1`,
		skillID,
	).Scan(&bodyEnc, &evalsJSON, &collectiveID)
	if err != nil {
		return out, err
	}
	currentHash := skills.ContentHash(bodyEnc, evalsJSON)

	if grade != "" {
		if grade == "gold" {
			// Stale if ANY enrolled target's most recent passing row predates
			// the skill's current content — SkillGrade's own rollup already
			// requires every target passing; this adds "and with today's
			// content," closing the up-to-an-hour window between an edit and
			// the next Gold sweep tick (ADR-0148 §Context 1).
			err = s.pool.QueryRow(ctx, `
				SELECT EXISTS (
				  SELECT 1 FROM skill_gold_targets t
				  WHERE t.skill_id = $1
				    AND (SELECT content_hash FROM skill_evals se
				         WHERE se.skill_id = $1 AND se.kind = 'gold'
				           AND se.vendor = t.vendor AND se.model = t.model AND se.status = 'passed'
				         ORDER BY se.created_at DESC LIMIT 1) IS DISTINCT FROM $2
				)`, skillID, currentHash,
			).Scan(&out.GradeStale)
		} else {
			// bronze | silver: compare the latest passing row for that exact
			// kind — a stale Silver row must not be masked by an older,
			// still-hash-matching Bronze pass, or vice versa.
			var rowHash, rowVendor, rowModel string
			var pinned bool
			err = s.pool.QueryRow(ctx, `
				SELECT content_hash, vendor, model, model_pinned FROM skill_evals
				WHERE skill_id = $1 AND kind = $2 AND status = 'passed'
				ORDER BY created_at DESC LIMIT 1`,
				skillID, grade,
			).Scan(&rowHash, &rowVendor, &rowModel, &pinned)
			if err != nil {
				return out, err
			}
			if rowHash != currentHash {
				out.GradeStale = true
				out.GradeStaleReason = "content_changed"
			} else if grade == "silver" && !pinned && rowVendor != "" {
				// Model-change staleness (ADR-0148 §2) applies ONLY to a
				// default-chain Silver row (not pinned, Bronze makes no model
				// claim, Gold's explicit pins are handled above). Scoped to
				// the COLLECTIVE tier of ADR-0119's resolution chain only —
				// registry has no visibility into the partner-tier default or
				// the platform-env floor the gateway's resolveLLM also
				// consults, so this can miss a drift caused by those tiers.
				// A conservative false negative (not flagging something that
				// might have drifted) beats a false positive here.
				var defVendor, defModel string
				derr := s.pool.QueryRow(ctx,
					`SELECT COALESCE(default_vendor, ''), COALESCE(default_model, '')
					 FROM collective_llm_defaults WHERE collective_id = $1`,
					collectiveID,
				).Scan(&defVendor, &defModel)
				if derr != nil && !errors.Is(derr, pgx.ErrNoRows) {
					return out, derr
				}
				if defVendor != "" && (defVendor != rowVendor || (defModel != "" && defModel != rowModel)) {
					out.GradeStale = true
					out.GradeStaleReason = "model_changed"
				}
			}
		}
		if err != nil {
			return out, err
		}
		if grade == "gold" && out.GradeStale {
			out.GradeStaleReason = "content_changed"
		}
	}

	// AND NOT is_shadow (ADR-0181 §Slice 3): a shadow scan examines a staged
	// UPDATE candidate, never the live skill — its clean verdict must never
	// satisfy the live skill's own "audited-clean" rollup before that update
	// is actually taken.
	var shieldStatus, shieldHash string
	err = s.pool.QueryRow(ctx, `
		SELECT status, content_hash FROM skill_security_scans
		WHERE skill_id = $1 AND status IN ('clean', 'flagged', 'inconclusive') AND NOT is_shadow
		ORDER BY created_at DESC LIMIT 1`,
		skillID,
	).Scan(&shieldStatus, &shieldHash)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	out.Shield = shieldStatus
	if shieldStatus != "" {
		out.ShieldStale = shieldHash != currentHash
	}
	return out, nil
}

func (s pgxPluginStore) MarkSkillScanning(ctx context.Context, skillID string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE skills SET import_status = 'scanning' WHERE id = $1`,
		skillID,
	)
	return err
}

func (s pgxPluginStore) RecordExternalImport(ctx context.Context, skillID, sourceURL, sourceRef, resolvedCommit, skillPath, importedBy string) error {
	// A (re)import resets the drift state along with the provenance — the
	// freshly-recorded resolved_commit IS the upstream by definition at this
	// moment, so any previously-detected drift is consumed (ADR-0181 §Slice 2).
	_, err := s.pool.Exec(ctx, `
		INSERT INTO skill_external_imports (skill_id, source_url, source_ref, resolved_commit, skill_path, imported_by)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (skill_id) DO UPDATE SET
			source_url = EXCLUDED.source_url, source_ref = EXCLUDED.source_ref,
			resolved_commit = EXCLUDED.resolved_commit, skill_path = EXCLUDED.skill_path,
			imported_by = EXCLUDED.imported_by, imported_at = now(),
			drift_commit = '', drift_detected_at = NULL`,
		skillID, sourceURL, sourceRef, resolvedCommit, skillPath, importedBy,
	)
	return err
}

func (s pgxPluginStore) GetExternalImport(ctx context.Context, skillID string) (externalImportRow, bool, error) {
	var row externalImportRow
	var importedAt time.Time
	var driftDetected, lastChecked *time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT skill_id::text, source_url, source_ref, resolved_commit, skill_path, imported_at,
		       last_checked_at, drift_commit, drift_detected_at
		FROM skill_external_imports WHERE skill_id = $1`,
		skillID,
	).Scan(&row.SkillID, &row.SourceURL, &row.SourceRef, &row.ResolvedCommit, &row.SkillPath, &importedAt,
		&lastChecked, &row.DriftCommit, &driftDetected)
	if errors.Is(err, pgx.ErrNoRows) {
		return externalImportRow{}, false, nil
	}
	if err != nil {
		return externalImportRow{}, false, err
	}
	row.ImportedAt = importedAt.UTC().Format(time.RFC3339)
	row.LastCheckedAt = lastChecked
	row.DriftDetectedAt = driftDetected
	return row, true, nil
}

// ListDriftDueImports — the sweep's due-work query (ADR-0181 §Slice 2): only
// 'active' skills (a 'scanning'/'rejected' one has nothing to poll for), only
// re-resolvable refs (a pinned 40-hex SHA cannot drift by construction), only
// rows past the per-import floor, oldest-first so the per-tick cap's overflow
// rolls fairly to the next tick.
func (s pgxPluginStore) ListDriftDueImports(ctx context.Context, floor time.Duration, limit int) ([]driftDueRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT i.skill_id::text, i.source_url, i.source_ref, i.resolved_commit,
		       sk.workspace_id::text, sk.collective_id::text, i.skill_path, i.drift_commit
		FROM skill_external_imports i
		JOIN skills sk ON sk.id = i.skill_id
		WHERE sk.import_status = 'active'
		  AND i.source_ref !~ '^[0-9a-f]{40}$'
		  AND (i.last_checked_at IS NULL OR i.last_checked_at < now() - $1::interval)
		ORDER BY i.last_checked_at ASC NULLS FIRST
		LIMIT $2`,
		floor.String(), limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []driftDueRow
	for rows.Next() {
		var r driftDueRow
		if err := rows.Scan(&r.SkillID, &r.SourceURL, &r.SourceRef, &r.ResolvedCommit,
			&r.WorkspaceID, &r.CollectiveID, &r.SkillPath, &r.CurrentDriftCommit); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RecordDriftCheck reconciles the drift columns against one observed upstream
// hash. The "old" CTE captures the pre-update drift_commit/resolved_commit
// explicitly and every comparison — in the SET clause AND in RETURNING —
// reads from it, never from the bare (post-update) column names. This
// matters: unlike the SET clause's own right-hand sides (which Postgres
// always evaluates against the pre-update row within one UPDATE), a bare
// RETURNING reads the NEW row — so `RETURNING ($2 <> drift_commit)` after a
// SET that just wrote drift_commit = $2 would compare $2 against itself and
// always report false. Caught live: a real drift event set drift_commit
// correctly, but isNewDrift always came back false, so staging was silently
// unreachable in production despite passing unit tests (a fake store has no
// SQL RETURNING semantics to get wrong). The CTE is what makes "old" actually
// mean old.
func (s pgxPluginStore) RecordDriftCheck(ctx context.Context, skillID, observedHash string) (bool, error) {
	var isNewDrift bool
	err := s.pool.QueryRow(ctx, `
		WITH old AS (
			SELECT drift_commit, resolved_commit FROM skill_external_imports WHERE skill_id = $1
		)
		UPDATE skill_external_imports i SET
			last_checked_at = now(),
			drift_detected_at = CASE
				WHEN $2 = old.resolved_commit THEN NULL
				WHEN $2 <> old.drift_commit THEN now()
				ELSE i.drift_detected_at END,
			drift_commit = CASE WHEN $2 = old.resolved_commit THEN '' ELSE $2 END,
			candidate_state = CASE WHEN $2 <> old.drift_commit AND $2 <> old.resolved_commit THEN '' ELSE i.candidate_state END,
			candidate_frontmatter = CASE WHEN $2 <> old.drift_commit AND $2 <> old.resolved_commit THEN NULL ELSE i.candidate_frontmatter END,
			candidate_body_encrypted = CASE WHEN $2 <> old.drift_commit AND $2 <> old.resolved_commit THEN NULL ELSE i.candidate_body_encrypted END,
			candidate_body_iv = CASE WHEN $2 <> old.drift_commit AND $2 <> old.resolved_commit THEN NULL ELSE i.candidate_body_iv END,
			candidate_evals_json = CASE WHEN $2 <> old.drift_commit AND $2 <> old.resolved_commit THEN NULL ELSE i.candidate_evals_json END,
			shadow_scan_id = CASE WHEN $2 <> old.drift_commit AND $2 <> old.resolved_commit THEN NULL ELSE i.shadow_scan_id END
		FROM old
		WHERE i.skill_id = $1
		RETURNING ($2 <> old.drift_commit AND $2 <> old.resolved_commit)`,
		skillID, observedHash,
	).Scan(&isNewDrift)
	return isNewDrift, err
}

// StageCandidateContent writes a validated candidate's encrypted content and
// flips candidate_state to 'staged' — clearing any prior shadow_scan_id, since
// fresh content means any earlier scan (if one ever existed for this skill
// under a different, since-decayed drift_commit) no longer applies.
func (s pgxPluginStore) StageCandidateContent(ctx context.Context, skillID string, frontmatter []byte, bodyCT, bodyIV []byte, candidateEvals json.RawMessage) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE skill_external_imports SET
			candidate_state = 'staged', candidate_frontmatter = $2,
			candidate_body_encrypted = $3, candidate_body_iv = $4, candidate_evals_json = $5,
			shadow_scan_id = NULL
		WHERE skill_id = $1`,
		skillID, frontmatter, bodyCT, bodyIV, candidateEvals,
	)
	return err
}

// StageStaticFailure short-circuits a candidate that fails the same static-
// conformance gate a fresh import would clear (ADR-0152 §2) — no shield scan
// is meaningful for content that doesn't parse, so this writes the resolved/
// flagged verdict directly (the shared-schema precedent ADR-0152 §3 already
// established for cross-service writes) rather than routing through
// gateway's dispatch for a scan the content could never have passed anyway.
func (s pgxPluginStore) StageStaticFailure(ctx context.Context, skillID, collectiveID, candidateCommit, findingSummary string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var scanID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO skill_security_scans (skill_id, collective_id, status, severity, is_shadow, candidate_commit, completed_at)
		VALUES ($1, $2, 'flagged', 'high', true, $3, now())
		RETURNING id::text`,
		skillID, collectiveID, candidateCommit,
	).Scan(&scanID); err != nil {
		return err
	}
	findingsJSON, _ := json.Marshal([]map[string]string{
		{"field": "static", "message": findingSummary, "severity": "high"},
	})
	if _, err := tx.Exec(ctx, `
		INSERT INTO skill_security_scan_results (scan_id, adapter, status, severity, findings, completed_at)
		VALUES ($1, 'skillspec-static', 'flagged', 'high', $2, now())`,
		scanID, findingsJSON,
	); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE skill_external_imports
		SET candidate_state = 'resolved', shadow_scan_id = $2,
		    candidate_frontmatter = NULL, candidate_body_encrypted = NULL, candidate_body_iv = NULL
		WHERE skill_id = $1`,
		skillID, scanID,
	); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s pgxPluginStore) SetSkillEvalsJSONIfEmpty(ctx context.Context, skillID string, evalsJSON json.RawMessage) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE skills SET evals_json = $2 WHERE id = $1 AND evals_json IS NULL`,
		skillID, evalsJSON,
	)
	return err
}

// TryPromoteShadowCandidate implements ADR-0181 §Slice 3's promotion path.
// Locks the import row for update so a concurrent decay (the drift sweep
// observing upstream moved again) can't race this read — either this
// transaction sees the candidate before decay clears it, or decay's
// transaction runs first and this one correctly finds nothing to promote.
func (s pgxPluginStore) TryPromoteShadowCandidate(ctx context.Context, skillID string) (string, json.RawMessage, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", nil, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var frontmatter, candidateEvals json.RawMessage
	var bodyCT, bodyIV []byte
	var driftCommit, scanID, scanStatus string
	err = tx.QueryRow(ctx, `
		SELECT i.candidate_frontmatter, i.candidate_body_encrypted, i.candidate_body_iv,
		       i.drift_commit, i.shadow_scan_id::text, sc.status, i.candidate_evals_json
		FROM skill_external_imports i
		JOIN skill_security_scans sc ON sc.id = i.shadow_scan_id
		WHERE i.skill_id = $1 AND i.candidate_state = 'resolved'
		FOR UPDATE OF i`,
		skillID,
	).Scan(&frontmatter, &bodyCT, &bodyIV, &driftCommit, &scanID, &scanStatus, &candidateEvals)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, false, nil
	}
	if err != nil {
		return "", nil, false, err
	}
	if scanStatus != "clean" {
		// Resolved but flagged/inconclusive — nothing to promote; the caller's
		// fallback reimport is the only path (same as a fresh rejected import).
		return "", nil, false, nil
	}

	var fm map[string]any
	_ = json.Unmarshal(frontmatter, &fm)
	name, _ := fm["name"].(string)

	if _, err := tx.Exec(ctx, `
		UPDATE skills SET name = $2, frontmatter = $3, body_encrypted = $4, body_iv = $5
		WHERE id = $1`,
		skillID, name, frontmatter, bodyCT, bodyIV,
	); err != nil {
		return "", nil, false, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE skill_external_imports SET
			resolved_commit = $2, drift_commit = '', drift_detected_at = NULL,
			candidate_state = '', candidate_frontmatter = NULL,
			candidate_body_encrypted = NULL, candidate_body_iv = NULL, candidate_evals_json = NULL,
			shadow_scan_id = NULL, imported_at = now()
		WHERE skill_id = $1`,
		skillID, driftCommit,
	); err != nil {
		return "", nil, false, err
	}
	// Re-admit this scan to the shield rollup as the skill's scan-of-record —
	// it examined exactly the content now live, so is_shadow=false is now
	// literally true, not a fiction (ADR-0181 §Slice 3).
	if _, err := tx.Exec(ctx, `UPDATE skill_security_scans SET is_shadow = false WHERE id = $1`, scanID); err != nil {
		return "", nil, false, err
	}
	// Foreign eval-suite interop (ADR-0181 §Slice 4) — never clobber: adopt
	// the candidate's evals only if the skill currently has none at all.
	if len(candidateEvals) > 0 {
		if _, err := tx.Exec(ctx,
			`UPDATE skills SET evals_json = $2 WHERE id = $1 AND evals_json IS NULL`,
			skillID, candidateEvals,
		); err != nil {
			return "", nil, false, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", nil, false, err
	}
	return name, frontmatter, true, nil
}

func (s pgxPluginStore) TouchDriftCheck(ctx context.Context, skillID string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE skill_external_imports SET last_checked_at = now() WHERE skill_id = $1`,
		skillID,
	)
	return err
}

// GetRejectionFindings reads the most recent terminal (flagged/inconclusive)
// scan for skillID and flattens every adapter's findings JSONB
// ([]skillspec.Finding-shaped, per skill_security_scan_results' own comment)
// into the plain adapter+message+severity summary a rejection surface shows.
// Best-effort per finding: a malformed findings blob for one adapter is
// skipped, not fatal to the whole read.
func (s pgxPluginStore) GetRejectionFindings(ctx context.Context, skillID string) ([]scanFindingSummary, error) {
	var scanID string
	err := s.pool.QueryRow(ctx, `
		SELECT id::text FROM skill_security_scans
		WHERE skill_id = $1 AND status IN ('flagged', 'inconclusive')
		ORDER BY created_at DESC LIMIT 1`,
		skillID,
	).Scan(&scanID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT adapter, status, severity, findings
		FROM skill_security_scan_results WHERE scan_id = $1
		ORDER BY adapter`,
		scanID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []scanFindingSummary
	for rows.Next() {
		var adapter, status, severity string
		var findingsJSON []byte
		if err := rows.Scan(&adapter, &status, &severity, &findingsJSON); err != nil {
			return nil, err
		}
		if status != "flagged" && status != "error" {
			continue
		}
		var findings []struct {
			Field    string `json:"field"`
			Message  string `json:"message"`
			Severity string `json:"severity"`
		}
		if err := json.Unmarshal(findingsJSON, &findings); err != nil || len(findings) == 0 {
			// error status with no structured findings still needs a reason.
			if status == "error" {
				out = append(out, scanFindingSummary{Adapter: adapter, Message: "scanner could not complete", Severity: severity})
			}
			continue
		}
		for _, f := range findings {
			sev := f.Severity
			if sev == "" {
				sev = severity
			}
			out = append(out, scanFindingSummary{Adapter: adapter, Message: f.Message, Severity: sev})
		}
	}
	return out, rows.Err()
}

func (s pgxPluginStore) GetSkillImportStatus(ctx context.Context, skillID string) (string, error) {
	var status string
	err := s.pool.QueryRow(ctx, `SELECT import_status FROM skills WHERE id = $1`, skillID).Scan(&status)
	return status, err
}

func (s pgxPluginStore) GetSkillWithBody(ctx context.Context, skillID string) (skillRow, error) {
	var sk skillRow
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, name, coalesce(frontmatter, '{}'), body_encrypted, body_iv, runtime_mode
		FROM skills WHERE id = $1`,
		skillID,
	).Scan(&sk.ID, &sk.Name, &sk.Frontmatter, &sk.BodyEncrypted, &sk.BodyIV, &sk.RuntimeMode)
	return sk, err
}

func (s pgxPluginStore) UpdateSkill(ctx context.Context, skillID, name string, frontmatter json.RawMessage, bodyEncrypted, bodyIV []byte, runtimeMode string) error {
	if runtimeMode == "" {
		runtimeMode = "sovereign"
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE skills SET name=$2, frontmatter=$3, body_encrypted=$4, body_iv=$5, runtime_mode=$6
		WHERE id=$1`,
		skillID, name, frontmatter, bodyEncrypted, bodyIV, runtimeMode,
	)
	return err
}

func (s pgxPluginStore) DeleteSkill(ctx context.Context, skillID string) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM skills WHERE id = $1`, skillID)
	return tag.RowsAffected(), err
}

func (s pgxPluginStore) ListAgentSkills(ctx context.Context, agentID, workspaceID string) ([]agentSkillRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT sk.id::text, sk.name, coalesce(sk.frontmatter, '{}'),
		       coalesce(ags.enabled, false)
		FROM skills sk
		LEFT JOIN agent_skills ags ON ags.skill_id = sk.id AND ags.agent_id = $1
		WHERE sk.workspace_id = $2
		  AND sk.import_status IN ('native', 'active')
		ORDER BY sk.name`,
		agentID, workspaceID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []agentSkillRow
	for rows.Next() {
		var r agentSkillRow
		if err := rows.Scan(&r.ID, &r.Name, &r.Frontmatter, &r.Enabled); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s pgxPluginStore) EnsureAgentPlugin(ctx context.Context, collectiveID, workspaceID, agentID string) (string, error) {
	var pluginID *string
	var agentName, agentDesc string
	// Only a plugin in the agent's own workspace counts as the agent's.
	err := s.pool.QueryRow(ctx, `
		SELECT pl.id::text, a.name, COALESCE(a.description, '')
		FROM agents a
		LEFT JOIN plugins pl ON pl.id = a.plugin_id AND pl.workspace_id = a.workspace_id
		WHERE a.id = $1`, agentID,
	).Scan(&pluginID, &agentName, &agentDesc)
	if err != nil {
		return "", err
	}
	if pluginID != nil && *pluginID != "" {
		return *pluginID, nil
	}
	// An agent that left a bundle goes back to the plugin it leads, if any.
	var id string
	err = s.pool.QueryRow(ctx, `
		SELECT id::text FROM plugins
		WHERE workspace_id = $1 AND primary_agent_id = $2
		ORDER BY created_at LIMIT 1`, workspaceID, agentID,
	).Scan(&id)
	// Otherwise seed a bundle from the agent: name, description, and the agent
	// itself as primary. The agent's enabled skills are not copied here — they
	// ship via agent_skills at assembly time and surface read-only on the
	// plugin page (plugin_skills is the separate, manually-curated extra layer).
	// Plugin names are unique in a workspace, so a taken name gets a suffix.
	for _, name := range []string{agentName, agentName + "-" + agentID} {
		if !errors.Is(err, pgx.ErrNoRows) {
			break
		}
		err = s.pool.QueryRow(ctx, `
			INSERT INTO plugins (collective_id, workspace_id, name, description, version, primary_agent_id)
			VALUES ($1, $2, $3, $4, '0.1.0', $5)
			ON CONFLICT (workspace_id, name) DO NOTHING
			RETURNING id::text`,
			collectiveID, workspaceID, name, agentDesc, agentID,
		).Scan(&id)
	}
	if err != nil {
		return "", err
	}
	_, err = s.pool.Exec(ctx,
		`UPDATE agents SET plugin_id = $2 WHERE id = $1`, agentID, id,
	)
	return id, err
}

func (s pgxPluginStore) GetAgentBundleAgents(ctx context.Context, agentID string) ([]agentRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT a.id::text, a.name,
		       lower(regexp_replace(a.name, '[^a-zA-Z0-9]+', '-', 'g')) AS slug,
		       COALESCE(to_char(a.hidden_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), '') AS hidden_at
		FROM agents a
		JOIN agents self ON self.plugin_id = a.plugin_id AND self.id = $1
		WHERE a.id != $1 AND a.plugin_id IS NOT NULL
		  AND a.workspace_id = self.workspace_id
		  AND a.withdrawn_at IS NULL
		ORDER BY a.created_at`,
		agentID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []agentRow
	for rows.Next() {
		var a agentRow
		if err := rows.Scan(&a.ID, &a.Name, &a.Slug, &a.HiddenAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s pgxPluginStore) GetWorkspaceAgentsForSkill(ctx context.Context, skillID, cid string) ([]skillAgentStatusRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT a.id::text, a.name, COALESCE(ags.enabled, false) AS enabled
		FROM agents a
		JOIN skills sk ON sk.workspace_id = a.workspace_id AND sk.id = $1::uuid
		LEFT JOIN agent_skills ags ON ags.agent_id = a.id AND ags.skill_id = $1::uuid
		WHERE a.collective_id = $2::uuid
		ORDER BY a.name`,
		skillID, cid,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []skillAgentStatusRow
	for rows.Next() {
		var r skillAgentStatusRow
		if err := rows.Scan(&r.ID, &r.Name, &r.Enabled); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s pgxPluginStore) SetAgentPlugin(ctx context.Context, agentID, pluginID string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE agents a SET plugin_id = pl.id
		FROM plugins pl
		WHERE a.id = $1 AND pl.id = $2
		  AND pl.collective_id = a.collective_id AND pl.workspace_id = a.workspace_id`,
		agentID, pluginID,
	)
	return tag.RowsAffected() > 0, err
}

func (s pgxPluginStore) DetachAgentFromBundle(ctx context.Context, agentID, otherID string) (bool, error) {
	// An agent that led the shared plugin hands the lead to the one that stays,
	// so it does not rejoin the plugin the next time its own is ensured.
	tag, err := s.pool.Exec(ctx, `
		WITH detached AS (
			UPDATE agents o SET plugin_id = NULL
			FROM agents self
			WHERE self.id = $1 AND o.id = $2 AND o.id <> self.id
			  AND o.plugin_id = self.plugin_id
			RETURNING self.id AS stays, self.plugin_id, o.id AS gone
		), relead AS (
			UPDATE plugins pl SET primary_agent_id = d.stays
			FROM detached d
			WHERE pl.id = d.plugin_id AND pl.primary_agent_id = d.gone
		)
		SELECT 1 FROM detached`,
		agentID, otherID,
	)
	return tag.RowsAffected() > 0, err
}

func (s pgxPluginStore) ToggleAgentSkill(ctx context.Context, agentID, skillID string, enabled bool) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE agent_skills SET enabled=$3 WHERE agent_id=$1 AND skill_id=$2`,
		agentID, skillID, enabled,
	)
	return tag.RowsAffected(), err
}

func (s pgxPluginStore) AddSkillToPlugin(ctx context.Context, pluginID, skillID string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO plugin_skills (collective_id, plugin_id, skill_id)
		SELECT collective_id, id, $2::uuid FROM plugins WHERE id = $1
		ON CONFLICT DO NOTHING`,
		pluginID, skillID,
	)
	return err
}

func (s pgxPluginStore) SetSkillImportProvenance(ctx context.Context, skillID, sourceSkillID, importedGrade string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE skills SET imported_from_skill_id = $2, imported_grade = $3, imported_at = now()
		WHERE id = $1`,
		skillID, sourceSkillID, importedGrade,
	)
	return err
}

func (s pgxPluginStore) RemoveSkillFromPlugin(ctx context.Context, pluginID, skillID string) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM plugin_skills WHERE plugin_id = $1 AND skill_id = $2`,
		pluginID, skillID,
	)
	return tag.RowsAffected(), err
}

func (s pgxPluginStore) ListWorkspaceSkills(ctx context.Context, collectiveID, workspaceSlug string) ([]workspaceSkillRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT sk.id::text, sk.name, coalesce(sk.frontmatter, '{}'),
		       coalesce(p.id::text, ''), coalesce(p.name, ''), (sk.listed_at IS NOT NULL)
		FROM skills sk
		LEFT JOIN plugin_skills psk ON psk.skill_id = sk.id
		LEFT JOIN plugins p ON p.id = psk.plugin_id
		JOIN workspaces w ON w.id = sk.workspace_id
		WHERE w.collective_id = $1 AND w.slug = $2
		  AND sk.import_status IN ('native', 'active')
		ORDER BY sk.name, p.name`,
		collectiveID, workspaceSlug,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []workspaceSkillRow
	for rows.Next() {
		var r workspaceSkillRow
		if err := rows.Scan(&r.ID, &r.Name, &r.Frontmatter, &r.PluginID, &r.PluginName, &r.Listed); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
