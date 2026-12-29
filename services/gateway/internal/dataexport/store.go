// Package dataexport implements data-portability export (GDPR Art. 20, #326).
// The Data & Privacy surface's second data-rights action alongside FR76
// deletion (deletion_requests.go, services/registry): a member requests a
// machine-readable archive of everything the platform holds about them.
// Delivery is async — the same queue-then-poll shape as FR76's deletion
// request, but the background job itself mirrors the gateway's River worker
// pattern rather than a bespoke ticker. Extracted ADR-0176.
//
//	POST /v1/me/data-export                       — queue an export (self only)
//	GET  /v1/me/data-export                        — list your own export requests
//	GET  /v1/me/data-export/{token}/download       — download a completed archive
package dataexport

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/services/gateway/internal/interactions"
)

// Request is one queued/completed export job (list + status view).
type Request struct {
	ID           string  `json:"id"`
	Status       string  `json:"status"`
	RequestedAt  string  `json:"requested_at"`
	CompletedAt  string  `json:"completed_at,omitempty"`
	ExpiresAt    string  `json:"expires_at,omitempty"`
	ArchiveBytes int64   `json:"archive_bytes,omitempty"`
	ErrorMsg     *string `json:"error_msg,omitempty"`
}

// Archive is a completed archive ready to stream.
type Archive struct {
	Bytes    []byte
	Filename string
}

// Store is the persistence + domain-gathering seam. The SQL implementation
// (PgxStore) is E2E-owned (ADR-0036 — like deletion_requests' Purge,
// cross-domain scoping is proven live, not faked); the orchestration in
// worker.go is unit-tested against a fake.
type Store interface {
	// Create queues a new export request for partnerID; returns the opaque
	// job id (also the eventual download token).
	Create(ctx context.Context, cid, partnerID string) (string, error)
	// List returns partnerID's own export requests, newest first.
	List(ctx context.Context, cid, partnerID string) ([]Request, error)
	// ClaimPending atomically claims one pending request for processing.
	ClaimPending(ctx context.Context) (id, cid, partnerID string, err error)
	// GetForDownload returns the archive IFF id belongs to partnerID and has
	// not expired — the ownership check the download handler depends on.
	GetForDownload(ctx context.Context, id, partnerID string) (Archive, bool, error)
	MarkCompleted(ctx context.Context, id string, archive []byte, expiresAt time.Time) error
	MarkFailed(ctx context.Context, id, errMsg string) error
	// CleanupExpired deletes rows (and their blobs) past expires_at; returns
	// the count removed, for the periodic sweep's log line.
	CleanupExpired(ctx context.Context) (int, error)

	// Per-domain gathers — each MUST scope strictly to (cid, partnerID). Kept
	// as separate seams (rather than one bulk exporter) so the tenant-isolation
	// unit test can assert every call receives the job's own partner id, never
	// anything client-supplied.
	GatherInteractions(ctx context.Context, cid, partnerID string) (json.RawMessage, error)
	GatherProfile(ctx context.Context, cid, partnerID string) (json.RawMessage, error)
	GatherUsage(ctx context.Context, cid, partnerID string) (json.RawMessage, error)
	GatherConsents(ctx context.Context, cid, partnerID string) (json.RawMessage, error)
	GatherACLHistory(ctx context.Context, cid, partnerID string) (json.RawMessage, error)

	// NotifyExportReady fires the completion notification (mirrors
	// skill_gold_store.go's NotifyPartner — a direct notifications +
	// channel_deliveries insert, ADR-0122).
	NotifyExportReady(ctx context.Context, cid, partnerID, preview string) error
}

// TTL is how long a completed archive stays downloadable before the cleanup
// sweep removes it. No more specific existing convention found for
// ephemeral-artifact retention, so this is the FR76-adjacent default (#326).
const TTL = 7 * 24 * time.Hour

// PgxStore is the Postgres-backed Store.
type PgxStore struct{ Pool *pgxpool.Pool }

func (s PgxStore) Create(ctx context.Context, cid, partnerID string) (string, error) {
	var id string
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO data_export_requests (collective_id, partner_id)
		VALUES ($1, $2)
		RETURNING id::text
	`, cid, partnerID).Scan(&id)
	return id, err
}

func (s PgxStore) List(ctx context.Context, cid, partnerID string) ([]Request, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, status, requested_at, completed_at, expires_at, archive_size, error_msg
		FROM data_export_requests
		WHERE collective_id = $1 AND partner_id = $2
		ORDER BY requested_at DESC
	`, cid, partnerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Request
	for rows.Next() {
		var d Request
		var requestedAt time.Time
		var completedAt, expiresAt *time.Time
		var archiveSize *int64
		if err := rows.Scan(&d.ID, &d.Status, &requestedAt, &completedAt, &expiresAt, &archiveSize, &d.ErrorMsg); err != nil {
			return nil, err
		}
		d.RequestedAt = requestedAt.UTC().Format(time.RFC3339)
		if completedAt != nil {
			d.CompletedAt = completedAt.UTC().Format(time.RFC3339)
		}
		if expiresAt != nil {
			d.ExpiresAt = expiresAt.UTC().Format(time.RFC3339)
		}
		if archiveSize != nil {
			d.ArchiveBytes = *archiveSize
		}
		out = append(out, d)
	}
	if out == nil {
		out = []Request{}
	}
	return out, nil
}

func (s PgxStore) ClaimPending(ctx context.Context) (string, string, string, error) {
	var id, cid, partnerID string
	err := s.Pool.QueryRow(ctx, `
		UPDATE data_export_requests
		SET status = 'processing'
		WHERE id = (
			SELECT id FROM data_export_requests
			WHERE status = 'pending'
			ORDER BY requested_at
			FOR UPDATE SKIP LOCKED
			LIMIT 1
		)
		RETURNING id::text, collective_id::text, partner_id::text
	`).Scan(&id, &cid, &partnerID)
	return id, cid, partnerID, err
}

// GetForDownload is the security-critical read: the WHERE clause requires
// BOTH the token (id) and the authenticated caller's own partner_id to
// match the same row — a valid token minted for a different partner returns
// zero rows, same as an unknown token (ok=false either way; the handler
// responds 404 in both cases so existence isn't leaked).
func (s PgxStore) GetForDownload(ctx context.Context, id, partnerID string) (Archive, bool, error) {
	var archive []byte
	err := s.Pool.QueryRow(ctx, `
		SELECT archive
		FROM data_export_requests
		WHERE id = $1::uuid AND partner_id = $2 AND status = 'completed'
		  AND (expires_at IS NULL OR expires_at > now())
	`, id, partnerID).Scan(&archive)
	if err != nil {
		if err == pgx.ErrNoRows {
			return Archive{}, false, nil
		}
		return Archive{}, false, err
	}
	return Archive{Bytes: archive, Filename: "collective-data-export.zip"}, true, nil
}

func (s PgxStore) MarkCompleted(ctx context.Context, id string, archive []byte, expiresAt time.Time) error {
	_, err := s.Pool.Exec(ctx, `
		UPDATE data_export_requests
		SET status = 'completed', archive = $2, archive_size = $3, completed_at = now(), expires_at = $4
		WHERE id = $1
	`, id, archive, len(archive), expiresAt)
	return err
}

func (s PgxStore) MarkFailed(ctx context.Context, id, errMsg string) error {
	_, err := s.Pool.Exec(ctx, `
		UPDATE data_export_requests
		SET status = 'failed', error_msg = $2, completed_at = now()
		WHERE id = $1
	`, id, errMsg)
	return err
}

// CleanupExpired drops both the row and its blob past expires_at (a plain
// DELETE clears both in one statement — no separate blob store to reconcile).
func (s PgxStore) CleanupExpired(ctx context.Context) (int, error) {
	tag, err := s.Pool.Exec(ctx, `
		DELETE FROM data_export_requests WHERE expires_at IS NOT NULL AND expires_at <= now()
	`)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// ---------------------------------------------------------------------------
// Domain gathers. Every query below is scoped by BOTH collective_id and
// partnerID — the single most security-critical invariant in this feature
// (#326 brief §6). None of these ever take a client-supplied id; the worker
// only ever calls them with args.PartnerID, which itself was derived from the
// authenticated caller at job-creation time (HandleCreateDataExport).
// ---------------------------------------------------------------------------

// exportInteraction is one interactions.json entry — the same Q/A shape the
// member already sees on GET /v1/me/interactions, not a raw column dump.
type exportInteraction struct {
	ID              string `json:"id"`
	Role            string `json:"role"` // "asker" or "owner" — which side partnerID was on
	CounterpartyID  string `json:"counterparty_partner_id"`
	AgentName       string `json:"agent_name"`
	EngagementLevel string `json:"engagement_level"`
	Status          string `json:"status"`
	Question        string `json:"question,omitempty"`
	Answer          string `json:"answer,omitempty"`
	OccurredAt      string `json:"occurred_at"`
}

func (s PgxStore) GatherInteractions(ctx context.Context, cid, partnerID string) (json.RawMessage, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT outbox_id::text,
		       CASE WHEN caller_partner = $2 THEN 'asker' ELSE 'owner' END,
		       CASE WHEN caller_partner = $2 THEN owner_partner::text ELSE caller_partner::text END,
		       agent_name, engagement_level, status, request_payload, response_payload, occurred_at
		FROM interactions
		WHERE collective_id = $1 AND (caller_partner = $2 OR owner_partner = $2)
		ORDER BY occurred_at DESC
	`, cid, partnerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []exportInteraction{}
	for rows.Next() {
		var e exportInteraction
		var occurredAt time.Time
		var reqPayload, respPayload json.RawMessage
		if err := rows.Scan(&e.ID, &e.Role, &e.CounterpartyID, &e.AgentName, &e.EngagementLevel,
			&e.Status, &reqPayload, &respPayload, &occurredAt); err != nil {
			return nil, err
		}
		e.OccurredAt = occurredAt.UTC().Format(time.RFC3339)
		e.Question = interactions.ExtractAsk(reqPayload)
		e.Answer = interactions.ExtractReply(respPayload)
		out = append(out, e)
	}
	return json.Marshal(map[string]any{"interactions": out})
}

// exportProfile is profile.json — partners + contractor_profiles, the fields
// the Profile page itself renders (services/web/templates/profile.html).
type exportProfile struct {
	Username       string   `json:"username"`
	DisplayName    string   `json:"display_name"`
	CreatedAt      string   `json:"created_at"`
	Availability   string   `json:"availability,omitempty"`
	Skills         []string `json:"skills,omitempty"`
	Contact        string   `json:"contact,omitempty"`
	Bio            string   `json:"bio,omitempty"`
	ProfileUpdated string   `json:"profile_updated_at,omitempty"`
}

func (s PgxStore) GatherProfile(ctx context.Context, cid, partnerID string) (json.RawMessage, error) {
	var p exportProfile
	var createdAt time.Time
	if err := s.Pool.QueryRow(ctx, `
		SELECT username, display_name, created_at
		FROM partners WHERE collective_id = $1 AND id = $2
	`, cid, partnerID).Scan(&p.Username, &p.DisplayName, &createdAt); err != nil {
		return nil, err
	}
	p.CreatedAt = createdAt.UTC().Format(time.RFC3339)

	var availability, contact, bio *string
	var skills []string
	var updatedAt *time.Time
	err := s.Pool.QueryRow(ctx, `
		SELECT availability, skills, contact, bio, updated_at
		FROM contractor_profiles WHERE partner_id = $1
	`, partnerID).Scan(&availability, &skills, &contact, &bio, &updatedAt)
	if err != nil && err != pgx.ErrNoRows {
		return nil, err
	}
	if err == nil {
		if availability != nil {
			p.Availability = *availability
		}
		p.Skills = skills
		if contact != nil {
			p.Contact = *contact
		}
		if bio != nil {
			p.Bio = *bio
		}
		if updatedAt != nil {
			p.ProfileUpdated = updatedAt.UTC().Format(time.RFC3339)
		}
	}
	return json.Marshal(p)
}

// exportUsageAggregate is one usage_aggregates row.
type exportUsageAggregate struct {
	AgentID          string `json:"agent_id"`
	EngagementLevel  string `json:"engagement_level"`
	PeriodDay        string `json:"period_day"`
	Status           string `json:"status"`
	InteractionCount int64  `json:"interaction_count"`
}

// exportLLMUsage is one llm_usage row this partner triggered.
type exportLLMUsage struct {
	Vendor       string `json:"vendor"`
	Model        string `json:"model"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	// ComputedCost is null, with CostNote, for a model with no price.
	ComputedCost *float64 `json:"computed_cost"`
	CostNote     string   `json:"cost_note,omitempty"`
	Currency     string   `json:"currency"`
	OccurredAt   string   `json:"occurred_at"`
}

func (s PgxStore) GatherUsage(ctx context.Context, cid, partnerID string) (json.RawMessage, error) {
	aggRows, err := s.Pool.Query(ctx, `
		SELECT agent_id::text, engagement_level, period_day, status, interaction_count
		FROM usage_aggregates
		WHERE collective_id = $1 AND caller_partner = $2
		ORDER BY period_day DESC
	`, cid, partnerID)
	if err != nil {
		return nil, err
	}
	aggregates := []exportUsageAggregate{}
	for aggRows.Next() {
		var a exportUsageAggregate
		var day time.Time
		if err := aggRows.Scan(&a.AgentID, &a.EngagementLevel, &day, &a.Status, &a.InteractionCount); err != nil {
			aggRows.Close()
			return nil, err
		}
		a.PeriodDay = day.Format("2006-01-02")
		aggregates = append(aggregates, a)
	}
	aggRows.Close()

	usageRows, err := s.Pool.Query(ctx, `
		SELECT vendor, model, input_tokens, output_tokens,
		       CASE WHEN priced_at IS NULL THEN NULL ELSE computed_cost END, currency, occurred_at
		FROM llm_usage
		WHERE collective_id = $1 AND caller_partner = $2
		ORDER BY occurred_at DESC
	`, cid, partnerID)
	if err != nil {
		return nil, err
	}
	defer usageRows.Close()
	llmUsage := []exportLLMUsage{}
	for usageRows.Next() {
		var u exportLLMUsage
		var occurredAt time.Time
		if err := usageRows.Scan(&u.Vendor, &u.Model, &u.InputTokens, &u.OutputTokens, &u.ComputedCost, &u.Currency, &occurredAt); err != nil {
			return nil, err
		}
		if u.ComputedCost == nil {
			u.CostNote = "no price set"
		}
		u.OccurredAt = occurredAt.UTC().Format(time.RFC3339)
		llmUsage = append(llmUsage, u)
	}
	return json.Marshal(map[string]any{"daily_aggregates": aggregates, "llm_usage": llmUsage})
}

// exportConsent mirrors consentStatus (services/registry/consent_store.go)
// without re-deriving the data-held inventory (that's redundant with the
// other four files in this same archive).
type exportConsent struct {
	Basis       string `json:"basis"`
	Description string `json:"description"`
	Mandatory   bool   `json:"mandatory"`
	Granted     bool   `json:"granted"`
}

func (s PgxStore) GatherConsents(ctx context.Context, cid, partnerID string) (json.RawMessage, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT processing_basis, granted, recorded_at
		FROM consent_preferences
		WHERE collective_id = $1 AND partner_id = $2
	`, cid, partnerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	prefs := map[string]bool{}
	var lastUpdated *time.Time
	for rows.Next() {
		var basis string
		var granted bool
		var recordedAt time.Time
		if err := rows.Scan(&basis, &granted, &recordedAt); err != nil {
			return nil, err
		}
		prefs[basis] = granted
		if lastUpdated == nil || recordedAt.After(*lastUpdated) {
			lastUpdated = &recordedAt
		}
	}

	out := map[string]any{"processing_bases": consentBases(prefs)}
	if lastUpdated != nil {
		out["last_updated"] = lastUpdated.UTC().Format(time.RFC3339)
	}
	return json.Marshal(out)
}

// consentBases lists the processing bases in the export, applying the
// Partner's recorded preferences to the optional ones.
func consentBases(prefs map[string]bool) []exportConsent {
	return []exportConsent{
		{Basis: "service_delivery", Description: "Processing necessary to deliver platform services (cannot be withdrawn while account is active)", Mandatory: true, Granted: true},
		{Basis: "analytics", Description: "Aggregate platform usage statistics used to improve performance", Mandatory: false, Granted: valueOrDefault(prefs, "analytics", true)},
		{Basis: "training", Description: "Your preference is recorded. The platform has no training pipeline, and the setting does not change what an outside service does with content sent to it", Mandatory: false, Granted: valueOrDefault(prefs, "training", true)},
	}
}

func valueOrDefault(m map[string]bool, k string, def bool) bool {
	if v, ok := m[k]; ok {
		return v
	}
	return def
}

// exportRoleAssignment is one current role_assignments row.
type exportRoleAssignment struct {
	RoleSlug  string `json:"role_slug"`
	ScopeType string `json:"scope_type"`
	ScopeName string `json:"scope_name,omitempty"`
	ScopeID   string `json:"scope_id"`
	GrantedAt string `json:"granted_at"`
	GrantedBy string `json:"granted_by_username,omitempty"`
}

// exportAgentACL is one current agent_acls row where this partner is the
// subject.
type exportAgentACL struct {
	AgentName   string `json:"agent_name"`
	WorkspaceID string `json:"workspace_id"`
	Level       string `json:"level"`
	GrantedAt   string `json:"granted_at"`
}

// exportACLChange is one historical acl_changes row that named this partner
// as a subject, either before or after the change.
type exportACLChange struct {
	AgentName   string `json:"agent_name"`
	ChangedAt   string `json:"changed_at"`
	ChangedBy   string `json:"changed_by_username"`
	BeforeLevel string `json:"before_level,omitempty"`
	AfterLevel  string `json:"after_level,omitempty"`
}

func (s PgxStore) GatherACLHistory(ctx context.Context, cid, partnerID string) (json.RawMessage, error) {
	subject := "partner:" + partnerID

	roleRows, err := s.Pool.Query(ctx, `
		SELECT r.slug, ra.scope_type, ra.scope_id::text, ra.granted_at,
		       COALESCE(w.display_name, ''), COALESCE(gb.username, '')
		FROM role_assignments ra
		JOIN roles r ON r.id = ra.role_id
		LEFT JOIN workspaces w ON ra.scope_type = 'workspace' AND w.id = ra.scope_id
		LEFT JOIN partners gb ON gb.id = ra.granted_by
		WHERE ra.collective_id = $1 AND ra.partner_id = $2
		ORDER BY ra.granted_at DESC
	`, cid, partnerID)
	if err != nil {
		return nil, err
	}
	roles := []exportRoleAssignment{}
	for roleRows.Next() {
		var r exportRoleAssignment
		var grantedAt time.Time
		if err := roleRows.Scan(&r.RoleSlug, &r.ScopeType, &r.ScopeID, &grantedAt, &r.ScopeName, &r.GrantedBy); err != nil {
			roleRows.Close()
			return nil, err
		}
		r.GrantedAt = grantedAt.UTC().Format(time.RFC3339)
		roles = append(roles, r)
	}
	roleRows.Close()

	aclRows, err := s.Pool.Query(ctx, `
		SELECT a.name, a.workspace_id::text, aa.level, aa.created_at
		FROM agent_acls aa
		JOIN agents a ON a.id = aa.agent_id
		WHERE aa.collective_id = $1 AND aa.subject = $2
		ORDER BY aa.created_at DESC
	`, cid, subject)
	if err != nil {
		return nil, err
	}
	acls := []exportAgentACL{}
	for aclRows.Next() {
		var a exportAgentACL
		var createdAt time.Time
		if err := aclRows.Scan(&a.AgentName, &a.WorkspaceID, &a.Level, &createdAt); err != nil {
			aclRows.Close()
			return nil, err
		}
		a.GrantedAt = createdAt.UTC().Format(time.RFC3339)
		acls = append(acls, a)
	}
	aclRows.Close()

	// Historical acl_changes: scan the before/after snapshot arrays for an
	// entry naming this partner as subject. jsonb_array_elements + a
	// subject-match filter is the direct SQL equivalent of "was this partner
	// named in this change" — no app-side JSON scanning of every row.
	changeRows, err := s.Pool.Query(ctx, `
		SELECT a.name, ac.changed_at, cb.username,
		       (SELECT e->>'level' FROM jsonb_array_elements(ac.before_snapshot) e WHERE e->>'subject' = $2 LIMIT 1),
		       (SELECT e->>'level' FROM jsonb_array_elements(ac.after_snapshot) e WHERE e->>'subject' = $2 LIMIT 1)
		FROM acl_changes ac
		JOIN agents a ON a.id = ac.agent_id
		JOIN partners cb ON cb.id = ac.changed_by
		WHERE ac.collective_id = $1
		  AND (EXISTS (SELECT 1 FROM jsonb_array_elements(ac.before_snapshot) e WHERE e->>'subject' = $2)
		       OR EXISTS (SELECT 1 FROM jsonb_array_elements(ac.after_snapshot) e WHERE e->>'subject' = $2))
		ORDER BY ac.changed_at DESC
	`, cid, subject)
	if err != nil {
		return nil, err
	}
	defer changeRows.Close()
	changes := []exportACLChange{}
	for changeRows.Next() {
		var c exportACLChange
		var changedAt time.Time
		var before, after *string
		if err := changeRows.Scan(&c.AgentName, &changedAt, &c.ChangedBy, &before, &after); err != nil {
			return nil, err
		}
		c.ChangedAt = changedAt.UTC().Format(time.RFC3339)
		if before != nil {
			c.BeforeLevel = *before
		}
		if after != nil {
			c.AfterLevel = *after
		}
		changes = append(changes, c)
	}

	return json.Marshal(map[string]any{
		"current_role_assignments": roles,
		"current_agent_acls":       acls,
		"acl_change_history":       changes,
	})
}

func (s PgxStore) NotifyExportReady(ctx context.Context, cid, partnerID, preview string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var notifID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO notifications (collective_id, recipient_kind, recipient_id, notification_type, subject_id, preview)
		VALUES ($1, 'partner', $2, 'data_export.ready', gen_random_uuid(), $3)
		RETURNING id::text
	`, cid, partnerID, preview).Scan(&notifID); err != nil {
		return err
	}
	// Fan out to enabled routes (mirrors skill_gold_store.go's NotifyPartner —
	// ADR-0122; the notifier's own drainDeliveries loop polls channel_deliveries
	// regardless of which service inserted it).
	if _, err := tx.Exec(ctx, `
		INSERT INTO channel_deliveries (notification_id, route_id, status)
		SELECT $1, dr.id, 'pending'
		FROM delivery_routes dr
		WHERE dr.collective_id = $2 AND dr.recipient_kind = 'partner' AND dr.recipient_id = $3
		  AND dr.enabled = true AND dr.integration_id IS NOT NULL
		ON CONFLICT (notification_id, route_id) DO NOTHING
	`, notifID, cid, partnerID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
