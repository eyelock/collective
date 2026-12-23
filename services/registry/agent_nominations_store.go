package main

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// agentNomination is the internal shape of an agent_nominations row.
type agentNomination struct {
	ID           string
	CollectiveID string
	AgentID      string
	IsTemplate   bool
	Status       string
}

// agentNominationView is the collective.admin's review shape.
type agentNominationView struct {
	ID                  string `json:"nomination_id"`
	AgentID             string `json:"agent_id"` // lets a reviewer match this row to the agent's page (ADR-0109)
	AgentName           string `json:"agent_name"`
	AgentDescription    string `json:"agent_description"`
	NominatedByUsername string `json:"nominated_by_username"`
	IsTemplate          bool   `json:"is_template"`
	Rationale           string `json:"rationale"`
	Status              string `json:"status"`
	CreatedAt           string `json:"created_at"`
}

// agentNominationStatus is the owner-facing view of their agent's current
// nomination — drives the agent-detail Promote tab's "under review" state
// (ADR-0109) so a revisit remembers the agent is already offered up.
type agentNominationStatus struct {
	ID         string `json:"nomination_id"`
	IsTemplate bool   `json:"is_template"`
	Rationale  string `json:"rationale"`
	Status     string `json:"status"`
	CreatedAt  string `json:"created_at"`
}

// agentForNomination is the ownership snapshot the nominate gate needs.
type agentForNomination struct {
	OwnerScope  string
	WorkspaceID string
	Name        string
	Withdrawn   bool
	// CollectiveNameTaken is true when a collective-owned agent of the same name
	// already exists (e.g. this is a per-partner template copy, ADR-0095) — the
	// nominate gate refuses up front rather than letting it fail at approve.
	CollectiveNameTaken bool
}

// errAgentNotNominable is returned by Approve when the agent has stopped being a
// nominable partner-owned agent since the nomination was filed (withdrawn, or
// already promoted). errCollectiveNameTaken is returned when a collective agent
// of the same name already exists — the flip would trip the ADR-0094 partial
// unique index, so we refuse with a clear reason instead.
var (
	errAgentNotNominable   = errors.New("agent is no longer a nominable partner-owned agent")
	errCollectiveNameTaken = errors.New("a collective agent of that name already exists")
)

type agentNominationStore interface {
	AgentForNomination(ctx context.Context, collectiveID, agentID string) (agentForNomination, error)
	CreateAgentNomination(ctx context.Context, collectiveID, agentID, nominatedBy string, isTemplate bool, rationale string) (string, error)
	// ListAgentNominations returns the collective.admin review queue, newest
	// first, bounded by limit/offset (ADR-0139).
	ListAgentNominations(ctx context.Context, collectiveID, status string, limit, offset int) ([]agentNominationView, error)
	AgentNominationByID(ctx context.Context, collectiveID, id string) (agentNomination, error)
	// PendingNominationForAgent returns the agent's open nomination, if any, for
	// the owner's "under review" view. found=false when none is pending.
	PendingNominationForAgent(ctx context.Context, collectiveID, agentID string) (agentNominationStatus, bool, error)

	// Approve promotes the agent to collective ownership (ADR-0109) in one
	// transaction: re-scope the same row (owner_scope='collective', NULL
	// owner_partner, workspace_id homed in the collective workspace per ADR-0134
	// (the relaxed CHECK requires it), set is_template, drop plugin_id), keep its
	// ACLs (keyed by the unchanged id), mark the nomination
	// approved, emit agent.promoted. isTemplateOverride lets the admin choose the
	// kind at approve time; nil keeps the owner's proposed kind. Returns the
	// promoted agent's name. errAgentNotNominable / errCollectiveNameTaken signal
	// a conflict the handler maps to 409.
	Approve(ctx context.Context, collectiveID, nominationID, resolvedBy string, isTemplateOverride *bool) (string, error)
	Decline(ctx context.Context, collectiveID, nominationID, resolvedBy string) error
}

type pgxAgentNominationStore struct {
	pool *pgxpool.Pool
}

func (s pgxAgentNominationStore) AgentForNomination(ctx context.Context, collectiveID, agentID string) (agentForNomination, error) {
	var a agentForNomination
	err := s.pool.QueryRow(ctx, `
		SELECT a.owner_scope, COALESCE(a.workspace_id::text,''), a.name, (a.withdrawn_at IS NOT NULL),
		       EXISTS (
		           SELECT 1 FROM agents c
		           WHERE c.collective_id = a.collective_id AND c.owner_scope = 'collective'
		             AND c.name = a.name AND c.id <> a.id
		       )
		FROM agents a WHERE a.collective_id = $1 AND a.id = $2
	`, collectiveID, agentID).Scan(&a.OwnerScope, &a.WorkspaceID, &a.Name, &a.Withdrawn, &a.CollectiveNameTaken)
	return a, err
}

func (s pgxAgentNominationStore) CreateAgentNomination(ctx context.Context, collectiveID, agentID, nominatedBy string, isTemplate bool, rationale string) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var id string
	if err := tx.QueryRow(ctx, `
		INSERT INTO agent_nominations (collective_id, agent_id, nominated_by, is_template, rationale)
		VALUES ($1, $2, $3, $4, NULLIF($5,'')) RETURNING id::text
	`, collectiveID, agentID, nominatedBy, isTemplate, rationale).Scan(&id); err != nil {
		return "", err
	}
	if err := emitOutbox(ctx, tx, collectiveID, "agent.nominated", map[string]any{
		"nomination_id": id, "agent_id": agentID, "nominated_by": nominatedBy, "is_template": isTemplate,
	}); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return id, nil
}

func (s pgxAgentNominationStore) ListAgentNominations(ctx context.Context, collectiveID, status string, limit, offset int) ([]agentNominationView, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT n.id::text, a.id::text, a.name, COALESCE(a.description,''), nb.username,
		       n.is_template, COALESCE(n.rationale,''), n.status, n.created_at
		FROM agent_nominations n
		JOIN agents   a  ON a.collective_id  = n.collective_id AND a.id  = n.agent_id
		JOIN partners nb ON nb.collective_id = n.collective_id AND nb.id = n.nominated_by
		WHERE n.collective_id = $1 AND ($2 = '' OR n.status = $2)
		ORDER BY n.created_at DESC
		LIMIT $3 OFFSET $4
	`, collectiveID, status, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []agentNominationView{}
	for rows.Next() {
		var v agentNominationView
		var created time.Time
		if err := rows.Scan(&v.ID, &v.AgentID, &v.AgentName, &v.AgentDescription, &v.NominatedByUsername,
			&v.IsTemplate, &v.Rationale, &v.Status, &created); err != nil {
			return nil, err
		}
		v.CreatedAt = created.UTC().Format(time.RFC3339)
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s pgxAgentNominationStore) AgentNominationByID(ctx context.Context, collectiveID, id string) (agentNomination, error) {
	var n agentNomination
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, collective_id::text, agent_id::text, is_template, status
		FROM agent_nominations WHERE collective_id = $1 AND id = $2
	`, collectiveID, id).Scan(&n.ID, &n.CollectiveID, &n.AgentID, &n.IsTemplate, &n.Status)
	return n, err
}

func (s pgxAgentNominationStore) PendingNominationForAgent(ctx context.Context, collectiveID, agentID string) (agentNominationStatus, bool, error) {
	var n agentNominationStatus
	var created time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, is_template, COALESCE(rationale,''), status, created_at
		FROM agent_nominations
		WHERE collective_id = $1 AND agent_id = $2 AND status = 'pending'
		ORDER BY created_at DESC LIMIT 1
	`, collectiveID, agentID).Scan(&n.ID, &n.IsTemplate, &n.Rationale, &n.Status, &created)
	if errors.Is(err, pgx.ErrNoRows) {
		return agentNominationStatus{}, false, nil
	}
	if err != nil {
		return agentNominationStatus{}, false, err
	}
	n.CreatedAt = created.UTC().Format(time.RFC3339)
	return n, true, nil
}

func (s pgxAgentNominationStore) Approve(ctx context.Context, collectiveID, nominationID, resolvedBy string, isTemplateOverride *bool) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// What agent + proposed kind does this nomination carry?
	var agentID string
	var proposedTemplate bool
	if err := tx.QueryRow(ctx, `
		SELECT agent_id::text, is_template FROM agent_nominations
		WHERE id = $1 AND collective_id = $2
	`, nominationID, collectiveID).Scan(&agentID, &proposedTemplate); err != nil {
		return "", err
	}
	isTemplate := proposedTemplate
	if isTemplateOverride != nil {
		isTemplate = *isTemplateOverride
	}

	// The agent must still be a live partner-owned agent — it may have been
	// withdrawn or already promoted since the nomination was filed.
	var ownerScope, name string
	var withdrawn bool
	if err := tx.QueryRow(ctx, `
		SELECT owner_scope, name, (withdrawn_at IS NOT NULL)
		FROM agents WHERE collective_id = $1 AND id = $2
	`, collectiveID, agentID).Scan(&ownerScope, &name, &withdrawn); err != nil {
		return "", err
	}
	// The name-collision case is handled below with its own sentinel error
	// (errCollectiveNameTaken), so it is excluded from this guard.
	if ok, _ := canNominateAgent(ownerScope, withdrawn, false); !ok {
		return "", errAgentNotNominable
	}

	// Name-collision guard: a collective agent of the same name would trip the
	// ADR-0094 partial unique index on the flip. Refuse with a clear reason.
	var clash bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM agents
			WHERE collective_id = $1 AND owner_scope = 'collective' AND name = $2 AND id <> $3
		)
	`, collectiveID, name, agentID).Scan(&clash); err != nil {
		return "", err
	}
	if clash {
		return "", errCollectiveNameTaken
	}

	// ADR-0134: a collective agent is HOMED in the collective's own workspace
	// (owner_scope='collective', workspace_id NOT NULL, owner_partner NULL) — the
	// relaxed ownership CHECK requires it. Ensure that workspace exists (idempotent;
	// mirrors ProvisionCollectiveWorkspace + the 0134 backfill), then flip into it.
	if _, err := tx.Exec(ctx, `
		INSERT INTO workspaces (collective_id, slug, display_name, owner_scope)
		VALUES ($1, $2, 'Collective Workspace', 'collective')
		ON CONFLICT (collective_id, slug) DO NOTHING
	`, collectiveID, reservedCollectiveSlug); err != nil {
		return "", err
	}
	var collectiveWsID string
	if err := tx.QueryRow(ctx, `
		SELECT id::text FROM workspaces WHERE collective_id = $1 AND slug = $2
	`, collectiveID, reservedCollectiveSlug).Scan(&collectiveWsID); err != nil {
		return "", err
	}

	// Flip the same row in lock-step with the ADR-0134 ownership CHECK. The id is
	// unchanged, so ACLs / history / bundles follow for free; plugin_id is
	// dropped (a collective agent is not tied to one partner's plugin, ADR-0106).
	if _, err := tx.Exec(ctx, `
		UPDATE agents
		SET owner_scope = 'collective', owner_partner = NULL, workspace_id = $4,
		    is_template = $3, plugin_id = NULL
		WHERE collective_id = $1 AND id = $2
	`, collectiveID, agentID, isTemplate, collectiveWsID); err != nil {
		return "", err
	}

	if _, err := tx.Exec(ctx, `
		UPDATE agent_nominations SET status='approved', resolved_by=$2, resolved_at=now()
		WHERE id=$1 AND collective_id=$3
	`, nominationID, resolvedBy, collectiveID); err != nil {
		return "", err
	}
	if err := emitOutbox(ctx, tx, collectiveID, "agent.promoted", map[string]any{
		"nomination_id": nominationID, "agent_id": agentID, "name": name,
		"is_template": isTemplate, "resolved_by": resolvedBy,
	}); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return name, nil
}

func (s pgxAgentNominationStore) Decline(ctx context.Context, collectiveID, nominationID, resolvedBy string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
		UPDATE agent_nominations SET status='declined', resolved_by=$2, resolved_at=now()
		WHERE id=$1 AND collective_id=$3
	`, nominationID, resolvedBy, collectiveID); err != nil {
		return err
	}
	if err := emitOutbox(ctx, tx, collectiveID, "agent.nomination_declined", map[string]any{
		"nomination_id": nominationID,
	}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
