// Package integrations serves the unified `integrations` table (ADR-0086,
// evolving ADR-0070): every row is one named, credentialed integration
// INSTANCE with an owner scope: 'partner' (owned by one partner, creds under
// their workspace key) or 'collective' (owned by the collective itself,
// creds under the collective's key). Bindings always reference an instance
// id — there is no adapter-type fallback (ADR-0179 Tier 2 slice 4).
package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	jiraadapter "github.com/eyelock/collective/adapters/jira"
	"github.com/eyelock/collective/libs/skills"
	"github.com/eyelock/collective/services/gateway/internal/identityproof"
)

// ErrOwnerDeactivated is returned for the credentials of a personal
// integration whose owner is deactivated.
var ErrOwnerDeactivated = errors.New("owner deactivated")

// UsableOwner is the SQL that is true of an integrations row whose credentials may be used:
// collective-owned, or personal with an owner who is not deactivated
// (ADR-0144). It is read on every load, so nothing is switched off at
// deactivation or restored at reactivation.
const UsableOwner = `(integrations.owner_scope = 'collective' OR EXISTS (
	SELECT 1 FROM partners p
	WHERE p.id = integrations.partner_id AND p.deactivated_at IS NULL))`

// Owner scopes for an integration instance.
const (
	OwnerScopePartner    = "partner"
	OwnerScopeCollective = "collective"
)

// listTruncationLimit mirrors bindings' own LIMIT 500 defensive cap
// (binding_store.go, package main) — a pagination constant with no domain
// logic behind it, duplicated rather than imported (ADR-0179 slice 4, same
// shape as Stage 0's rowScanner/newUUID duplication).
const listTruncationLimit = 500

// Store is the data-access seam for integration instances.
type Store interface {
	// CreatePartnerIntegration registers a new instance. Credentials are
	// AES-256-GCM encrypted before storage: partner-owned under the workspace
	// key, collective-owned under the collective's key.
	CreatePartnerIntegration(ctx context.Context, p CreatePartnerIntegrationParams) (string, error)
	// ListPartnerIntegrations returns the instances partnerID owns.
	// Credentials are never included in the projection.
	ListPartnerIntegrations(ctx context.Context, collectiveID, partnerID string) ([]PartnerIntegrationSummary, error)
	// ListCollectiveIntegrations returns the collective-owned instances.
	ListCollectiveIntegrations(ctx context.Context, collectiveID string) ([]PartnerIntegrationSummary, error)
	// GetPartnerIntegrationCreds decrypts the credential map for ONE instance
	// of either scope. Internal gateway use only (dispatch path).
	GetPartnerIntegrationCreds(ctx context.Context, integrationID string) (map[string]string, error)
	// ListCredentialsForKindSpine decrypts EVERY registered instance of one
	// kind with the given spine enabled, in the collective — personal and
	// collective-owned alike — for the inbound-webhook resolver (try each
	// secret). Each row carries its scope and owner, which decide what a
	// delivery it verifies may reach (ADR-0093). Internal use only.
	ListCredentialsForKindSpine(ctx context.Context, collectiveID, kind, spine string) ([]IntegrationCreds, error)
	// DeleteIntegration removes one instance of either scope. Authorization
	// (row ownership / integration:manage) happens in the handler, per-row.
	DeleteIntegration(ctx context.Context, collectiveID, integrationID string) error
	// UpdateIntegration replaces an instance's display name and credentials.
	// creds is the FULL post-merge credential set (the handler merges the
	// submitted overlay onto the decrypted stored set — never a partial write);
	// it is re-encrypted under the row's own key. An empty displayName keeps
	// the stored one; a nil meta leaves meta untouched. enabledSpines is nil
	// to leave the capability set untouched, or the caller's already-validated
	// (against spinesForKind) replacement set — including an explicit empty
	// slice to clear every spine.
	UpdateIntegration(ctx context.Context, collectiveID, integrationID, displayName string, creds map[string]string, meta map[string]any, enabledSpines []string) error
	// IntegrationHead returns an instance's identity row — owner scope, owning
	// partner (partner-owned rows), and adapter type. The per-row authz guard
	// and the lender rule (ADR-0086/0087) both key off it. found=false when no
	// such instance exists in the collective.
	IntegrationHead(ctx context.Context, collectiveID, integrationID string) (head IntegrationHead, found bool, err error)
	// GetNotificationSenderCreds decrypts credentials for the collective-owned
	// email integration flagged as the notification sender
	// (meta->>'is_notification_sender' = 'true'). found=false when no instance
	// is designated. Used by the notifier's internal endpoint.
	GetNotificationSenderCreds(ctx context.Context, collectiveID string) (creds map[string]string, found bool, err error)
	// SetNotificationSender designates one collective-owned email instance as
	// the notification sender (and clears the flag on any previous designee).
	// integrationID must be a collective-owned email row.
	SetNotificationSender(ctx context.Context, collectiveID, integrationID string) error

	// ListCalendarIntegrationsForPolling returns every live ical/caldav
	// instance, ACROSS EVERY COLLECTIVE this gateway's database serves —
	// the calendar poll loop is a box-wide background process, not scoped to
	// one request's collective (ADR-0162 §6, epic #494 S4).
	ListCalendarIntegrationsForPolling(ctx context.Context) ([]CalendarIntegrationRow, error)
	// RecordPollResult updates one integration's poll bookkeeping: success
	// resets the consecutive-failure counter, failure increments it — the
	// fail-closed auto-confirm threshold (epic #494 item 5) reads this count.
	RecordPollResult(ctx context.Context, integrationID string, success bool) error
	// HasLiveCalendarIntegration reports whether partnerID has at least one
	// ical/caldav integration — the capability-by-exposure gate on selecting
	// "auto" confirmation mode (ADR-0162 §2, epic #494 item 5): auto is earned
	// by exposing full calendar visibility, never a default.
	HasLiveCalendarIntegration(ctx context.Context, collectiveID, partnerID string) (bool, error)
}

// CalendarIntegrationRow is one ical/caldav instance ready to poll: identity
// plus decrypted credentials plus its running failure count.
type CalendarIntegrationRow struct {
	ID                      string
	CollectiveID            string
	PartnerID               string
	Kind                    string
	Creds                   map[string]string
	ConsecutivePollFailures int
}

// IntegrationHead is the identity slice of one instance row — everything the
// per-row authz guard needs, nothing it doesn't (no credentials).
type IntegrationHead struct {
	OwnerScope    string
	PartnerID     string
	Kind          string
	EnabledSpines []string
	DisplayName   string
}

// CreatePartnerIntegrationParams holds the inputs for one registration.
// OwnerScope selects the shape: OwnerScopePartner requires PartnerID +
// WorkspaceID; OwnerScopeCollective forbids both.
type CreatePartnerIntegrationParams struct {
	CollectiveID  string
	OwnerScope    string
	PartnerID     string
	WorkspaceID   uuid.UUID
	Kind          string
	EnabledSpines []string
	DisplayName   string
	Credentials   map[string]string
	Meta          map[string]any
}

// PartnerIntegrationSummary is the API projection — secrets never leave the
// store. Config carries ONLY the whitelisted non-secret credential fields
// (nonSecretCredFields) so the edit form can prefill them; InboundReady says
// whether the instance carries its inbound secret (signing secret / webhook
// secret), i.e. whether deliveries to the inbound endpoint can verify against
// it — surfaced as the Inbound setup status in the UI.
type PartnerIntegrationSummary struct {
	ID         string `json:"id"`
	OwnerScope string `json:"owner_scope"`
	// Kind and EnabledSpines are the credential capability model (ADR-0180):
	// Kind names the external system, EnabledSpines the spines this specific
	// row's grants may back — always a subset of spinesForKind[Kind].
	Kind          string            `json:"kind"`
	EnabledSpines []string          `json:"enabled_spines"`
	DisplayName   string            `json:"display_name"`
	Meta          map[string]any    `json:"meta,omitempty"`
	Config        map[string]string `json:"config,omitempty"`
	// CredsPresent lists the credential KEYS that currently hold a value —
	// presence only, never values — so the edit form can mark write-only
	// secrets as "saved" instead of rendering a void that reads as unset.
	CredsPresent []string `json:"creds_present,omitempty"`
	CreatedAt    string   `json:"created_at"`
	InboundReady bool     `json:"inbound_ready"`
}

// presentKeys projects the names of the non-empty credential fields.
func presentKeys(creds map[string]string) []string {
	var out []string
	for k, v := range creds {
		if v != "" {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// nonSecretCredFields is the strict whitelist of credential fields the API may
// expose for edit-form prefill. Tokens and secrets (bot_token, token,
// signing_secret, webhook_secret, secret_key, access_key) are write-only —
// they NEVER appear here.
//
// A field missing from this list doesn't fail loudly: it saves fine (the web
// handler's credsFromForm/mergeCreds path doesn't consult this whitelist at
// all), but every subsequent GET silently drops it from Config, so the edit
// form's `{{cfg $r "..."}}` prefill renders blank forever — reads exactly
// like "my save didn't persist" even though it did (smtp_username, fixed
// 2026-07). When adding a new non-secret field to
// integration_cred_fields in partials/integrations.html (any input that
// prefills via `cfg $r "..."`, not `credSet`/write-only), add its key here
// in the SAME change — grep the template for `cfg \$r "` to check every
// existing key is still covered here after editing either file.
var nonSecretCredFields = []string{
	"org", "api_base", "site_url", "account_email", "endpoint_url", "bucket", "region", "prefix",
	"smtp_host", "smtp_port", "smtp_security", "smtp_username", "from_address", "from_name",
	"reply_to", "tls_skip_verify", "inbound_mode", "imap_host", "imap_port", "imap_username",
	"caldav_url", "caldav_username", // caldav (ADR-0162 §6) — server/account identity, not secret
}

// nonSecretConfig projects the whitelist out of a decrypted credential map.
func nonSecretConfig(creds map[string]string) map[string]string {
	out := map[string]string{}
	for _, k := range nonSecretCredFields {
		if v := creds[k]; v != "" {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// withSiteURL returns a Jira credential set that names its site address as
// site_url, filling it from api_base where only that is set (jira.SiteURL).
// Other kinds are returned as they are.
func withSiteURL(kind string, creds map[string]string) map[string]string {
	if kind != "jira" || creds["site_url"] != "" || creds["api_base"] == "" {
		return creds
	}
	out := maps.Clone(creds)
	out["site_url"] = jiraadapter.SiteURL(creds)
	return out
}

// canonicalCreds is the form a credential set is saved in: for Jira the site
// address is site_url alone.
func canonicalCreds(kind string, creds map[string]string) map[string]string {
	if kind != "jira" {
		return creds
	}
	out := maps.Clone(withSiteURL(kind, creds))
	delete(out, "api_base")
	return out
}

// inboundSecretKey names the credential field that authenticates inbound
// deliveries for a credential kind — empty when the kind has no inbound path.
func inboundSecretKey(kind string) string {
	switch kind {
	case "slack":
		return "signing_secret"
	case "github", "jira":
		return "webhook_secret"
	}
	return ""
}

// IntegrationCreds pairs an instance id with its decrypted credentials —
// internal resolver use only, never serialized to API callers.
type IntegrationCreds struct {
	ID          string
	DisplayName string
	OwnerScope  string
	PartnerID   string // the owner of a partner-owned instance, else ""
	Creds       map[string]string
}

// PgxStore is the Postgres-backed implementation of Store.
type PgxStore struct {
	Pool     *pgxpool.Pool
	KeyStore skills.KeyStore
}

// integrationKeyID returns the encryption key id for an instance row: the
// workspace for partner-owned rows, the collective itself for collective-owned
// rows (workspace_keys serves per-scope-UUID keys per ADR-0086).
func integrationKeyID(ownerScope, collectiveID string, workspaceID *uuid.UUID) (uuid.UUID, error) {
	if ownerScope == OwnerScopeCollective {
		return uuid.Parse(collectiveID)
	}
	if workspaceID == nil {
		return uuid.Nil, errors.New("partner-owned integration missing workspace id")
	}
	return *workspaceID, nil
}

func (s PgxStore) CreatePartnerIntegration(ctx context.Context, p CreatePartnerIntegrationParams) (string, error) {
	if p.OwnerScope == "" {
		p.OwnerScope = OwnerScopePartner
	}
	credsJSON, err := json.Marshal(p.Credentials)
	if err != nil {
		return "", err
	}
	wsID := p.WorkspaceID
	var wsPtr *uuid.UUID
	var partnerVal any
	var workspaceVal any
	if p.OwnerScope == OwnerScopePartner {
		wsPtr = &wsID
		partnerVal, workspaceVal = p.PartnerID, p.WorkspaceID
	}
	keyID, err := integrationKeyID(p.OwnerScope, p.CollectiveID, wsPtr)
	if err != nil {
		return "", err
	}
	ct, iv, err := skills.Encrypt(ctx, keyID, credsJSON, s.KeyStore)
	if err != nil {
		return "", err
	}
	metaJSON, err := json.Marshal(p.Meta)
	if err != nil {
		return "", err
	}

	var id string
	err = s.Pool.QueryRow(ctx, `
		INSERT INTO integrations
		  (collective_id, owner_scope, partner_id, workspace_id, kind, enabled_spines,
		   display_name, credentials_encrypted, credentials_iv, meta)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING id::text
	`, p.CollectiveID, p.OwnerScope, partnerVal, workspaceVal, p.Kind, p.EnabledSpines,
		p.DisplayName, ct, iv, metaJSON).Scan(&id)
	return id, err
}

func (s PgxStore) ListPartnerIntegrations(ctx context.Context, collectiveID, partnerID string) ([]PartnerIntegrationSummary, error) {
	return s.listIntegrations(ctx, `
		SELECT id::text, owner_scope, workspace_id, kind, enabled_spines, display_name, meta, created_at,
		       credentials_encrypted, credentials_iv
		FROM integrations
		WHERE collective_id = $1 AND owner_scope = 'partner' AND partner_id = $2
		ORDER BY kind, display_name
		LIMIT 500
	`, collectiveID, partnerID)
}

func (s PgxStore) ListCollectiveIntegrations(ctx context.Context, collectiveID string) ([]PartnerIntegrationSummary, error) {
	return s.listIntegrations(ctx, `
		SELECT id::text, owner_scope, workspace_id, kind, enabled_spines, display_name, meta, created_at,
		       credentials_encrypted, credentials_iv
		FROM integrations
		WHERE collective_id = $1 AND owner_scope = 'collective'
		ORDER BY kind, display_name
		LIMIT 500
	`, collectiveID)
}

// listIntegrations builds the API projection. The first arg is the collective
// id (key namespace); each row is decrypted to project the non-secret Config
// whitelist (edit-form prefill) and, for inbound-capable adapters, the
// InboundReady flag — a decrypt failure degrades both, never fails the list.
func (s PgxStore) listIntegrations(ctx context.Context, query string, collectiveID string, args ...any) ([]PartnerIntegrationSummary, error) {
	rows, err := s.Pool.Query(ctx, query, append([]any{collectiveID}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type credRef struct {
		idx        int
		ownerScope string
		wsID       *uuid.UUID
		ct, iv     []byte
	}
	var pending []credRef
	out := []PartnerIntegrationSummary{}
	for rows.Next() {
		var sum PartnerIntegrationSummary
		var metaRaw []byte
		var createdAt time.Time
		var wsID *uuid.UUID
		var ct, iv []byte
		if err := rows.Scan(&sum.ID, &sum.OwnerScope, &wsID, &sum.Kind, &sum.EnabledSpines, &sum.DisplayName, &metaRaw, &createdAt, &ct, &iv); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(metaRaw, &sum.Meta)
		sum.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		pending = append(pending, credRef{idx: len(out), ownerScope: sum.OwnerScope, wsID: wsID, ct: ct, iv: iv})
		out = append(out, sum)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == listTruncationLimit {
		slog.Default().Warn("integration list truncated at LIMIT cap",
			"collective_id", collectiveID, "limit", listTruncationLimit)
	}
	for _, ref := range pending {
		keyID, err := integrationKeyID(ref.ownerScope, collectiveID, ref.wsID)
		if err != nil {
			continue
		}
		creds, err := s.decryptCreds(ctx, keyID, ref.ct, ref.iv)
		if err != nil {
			continue
		}
		out[ref.idx].Config = nonSecretConfig(withSiteURL(out[ref.idx].Kind, creds))
		out[ref.idx].CredsPresent = presentKeys(creds)
		if key := inboundSecretKey(out[ref.idx].Kind); key != "" {
			out[ref.idx].InboundReady = creds[key] != ""
		}
	}
	return out, nil
}

func (s PgxStore) GetPartnerIntegrationCreds(ctx context.Context, integrationID string) (map[string]string, error) {
	var ownerScope, collectiveID string
	var workspaceID *uuid.UUID
	var ct, iv []byte
	var usable bool
	err := s.Pool.QueryRow(ctx, `
		SELECT owner_scope, collective_id::text, workspace_id, credentials_encrypted, credentials_iv,
		       `+UsableOwner+`
		FROM integrations
		WHERE id = $1::uuid
	`, integrationID).Scan(&ownerScope, &collectiveID, &workspaceID, &ct, &iv, &usable)
	if err != nil {
		return nil, err
	}
	if !usable {
		return nil, ErrOwnerDeactivated
	}
	keyID, err := integrationKeyID(ownerScope, collectiveID, workspaceID)
	if err != nil {
		return nil, err
	}
	return s.decryptCreds(ctx, keyID, ct, iv)
}

// ListCredentialsForKindSpine decrypts every instance of one kind with the
// given spine enabled, each under its own key (workspace key for partner
// rows, collective key for collective rows — integrationKeyID).
func (s PgxStore) ListCredentialsForKindSpine(ctx context.Context, collectiveID, kind, spine string) ([]IntegrationCreds, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, owner_scope, COALESCE(partner_id::text, ''), workspace_id, display_name,
		       credentials_encrypted, credentials_iv
		FROM integrations
		WHERE collective_id = $1 AND kind = $2 AND $3 = ANY(enabled_spines)
		  AND `+UsableOwner+`
		ORDER BY display_name LIMIT 500
	`, collectiveID, kind, spine)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []IntegrationCreds
	for rows.Next() {
		var ic IntegrationCreds
		var workspaceID *uuid.UUID
		var ct, iv []byte
		if err := rows.Scan(&ic.ID, &ic.OwnerScope, &ic.PartnerID, &workspaceID, &ic.DisplayName, &ct, &iv); err != nil {
			return nil, err
		}
		keyID, err := integrationKeyID(ic.OwnerScope, collectiveID, workspaceID)
		if err != nil {
			return nil, err
		}
		creds, err := s.decryptCreds(ctx, keyID, ct, iv)
		if err != nil {
			return nil, err
		}
		ic.Creds = creds
		out = append(out, ic)
	}
	if len(out) == listTruncationLimit {
		slog.Default().Warn("credential list truncated at LIMIT cap",
			"collective_id", collectiveID, "kind", kind, "spine", spine, "limit", listTruncationLimit)
	}
	return out, rows.Err()
}

func (s PgxStore) decryptCreds(ctx context.Context, keyID uuid.UUID, ct, iv []byte) (map[string]string, error) {
	plaintext, err := skills.Decrypt(ctx, keyID, ct, iv, s.KeyStore)
	if err != nil {
		return nil, err
	}
	var creds map[string]string
	if err := json.Unmarshal(plaintext, &creds); err != nil {
		return nil, err
	}
	return creds, nil
}

func (s PgxStore) DeleteIntegration(ctx context.Context, collectiveID, integrationID string) error {
	_, err := s.Pool.Exec(ctx, `
		DELETE FROM integrations
		WHERE collective_id = $1 AND id = $2::uuid
	`, collectiveID, integrationID)
	return err
}

func (s PgxStore) UpdateIntegration(ctx context.Context, collectiveID, integrationID, displayName string, creds map[string]string, meta map[string]any, enabledSpines []string) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		// The row's own key (workspace for partner rows, collective for collective
		// rows) re-encrypts the full merged set — never a partial write.
		var ownerScope, kind, name string
		var workspaceID *uuid.UUID
		var oldCT, oldIV []byte
		err := tx.QueryRow(ctx, `
			SELECT owner_scope, workspace_id, kind, display_name, credentials_encrypted, credentials_iv
			FROM integrations
			WHERE collective_id = $1 AND id = $2::uuid
			FOR UPDATE
		`, collectiveID, integrationID).Scan(&ownerScope, &workspaceID, &kind, &name, &oldCT, &oldIV)
		if err != nil {
			return err
		}
		keyID, err := integrationKeyID(ownerScope, collectiveID, workspaceID)
		if err != nil {
			return err
		}
		stored, err := s.decryptCreds(ctx, keyID, oldCT, oldIV)
		if err != nil {
			return err
		}
		next := canonicalCreds(kind, keepSlackTeam(kind, stored, creds))
		moved := pointsElsewhere(kind, stored, next)
		if moved {
			next = dropKeptWebhookSecret(stored, next)
		}
		credsJSON, err := json.Marshal(next)
		if err != nil {
			return err
		}
		ct, iv, err := skills.Encrypt(ctx, keyID, credsJSON, s.KeyStore)
		if err != nil {
			return err
		}
		var metaArg any
		if meta != nil {
			metaArg, err = json.Marshal(meta)
			if err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `
			UPDATE integrations
			SET display_name = COALESCE(NULLIF($3, ''), display_name),
			    credentials_encrypted = $4,
			    credentials_iv = $5,
			    meta = COALESCE($6, meta),
			    enabled_spines = COALESCE($7, enabled_spines)
			WHERE collective_id = $1 AND id = $2::uuid
		`, collectiveID, integrationID, displayName, ct, iv, metaArg, enabledSpinesArg(enabledSpines)); err != nil {
			return err
		}
		if !moved {
			return nil
		}
		if displayName != "" {
			name = displayName
		}
		return identityproof.EndForIntegration(ctx, tx, collectiveID, integrationID, name)
	})
}

// keepSlackTeam returns the credentials to store. An edit that leaves the Slack
// token as it was keeps the team already learned for it.
func keepSlackTeam(kind string, stored, next map[string]string) map[string]string {
	if kind != "slack" || stored["team_id"] == "" || next["bot_token"] != stored["bot_token"] {
		return next
	}
	out := make(map[string]string, len(next))
	for k, v := range next {
		out[k] = v
	}
	out["team_id"] = stored["team_id"]
	return out
}

// dropKeptWebhookSecret returns the credentials of a moved integration without a
// webhook secret carried over from before the move, so the system it pointed at
// can no longer sign a delivery. Inbound stays off until another one is set.
func dropKeptWebhookSecret(stored, next map[string]string) map[string]string {
	if next["webhook_secret"] != stored["webhook_secret"] {
		return next
	}
	out := maps.Clone(next)
	delete(out, "webhook_secret")
	return out
}

// pointsElsewhere reports whether an edit points the integration at another
// system, so that a handle proven through it may no longer be the same person's:
// a changed address, or a new Slack token not confirmed as the same team.
func pointsElsewhere(kind string, stored, next map[string]string) bool {
	moved := func(field, unset string) bool {
		address := func(creds map[string]string) string {
			if a := strings.TrimRight(strings.TrimSpace(creds[field]), "/"); a != "" {
				return a
			}
			return unset
		}
		return address(stored) != address(next)
	}
	switch kind {
	case "slack":
		if moved("api_base", "https://slack.com/api") {
			return true
		}
		return next["bot_token"] != stored["bot_token"] &&
			(next["team_id"] == "" || next["team_id"] != stored["team_id"])
	case "github":
		return moved("api_base", "https://api.github.com")
	case "jira":
		// Compared as one address, whichever field name each side holds it under.
		stored, next = canonicalCreds(kind, stored), canonicalCreds(kind, next)
		return moved("site_url", "")
	}
	return false
}

// enabledSpinesArg passes nil through as SQL NULL (COALESCE keeps the stored
// value) and any non-nil slice — including an explicitly empty one — as the
// replacement array.
func enabledSpinesArg(spines []string) any {
	if spines == nil {
		return nil
	}
	return spines
}

func (s PgxStore) GetNotificationSenderCreds(ctx context.Context, collectiveID string) (map[string]string, bool, error) {
	var ownerScope string
	var workspaceID *uuid.UUID
	var ct, iv []byte
	err := s.Pool.QueryRow(ctx, `
		SELECT owner_scope, workspace_id, credentials_encrypted, credentials_iv
		FROM integrations
		WHERE collective_id = $1
		  AND kind = 'email'
		  AND owner_scope = 'collective'
		  AND meta->>'is_notification_sender' = 'true'
		LIMIT 1
	`, collectiveID).Scan(&ownerScope, &workspaceID, &ct, &iv)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	keyID, err := integrationKeyID(ownerScope, collectiveID, workspaceID)
	if err != nil {
		return nil, false, err
	}
	plain, err := skills.Decrypt(ctx, keyID, ct, iv, s.KeyStore)
	if err != nil {
		return nil, false, err
	}
	var creds map[string]string
	if err := json.Unmarshal(plain, &creds); err != nil {
		return nil, false, err
	}
	return creds, true, nil
}

func (s PgxStore) SetNotificationSender(ctx context.Context, collectiveID, integrationID string) error {
	// Clear any existing designee first, then flag the new one.
	_, err := s.Pool.Exec(ctx, `
		UPDATE integrations
		SET meta = meta - 'is_notification_sender'
		WHERE collective_id = $1
		  AND kind = 'email'
		  AND owner_scope = 'collective'
		  AND meta ? 'is_notification_sender'
	`, collectiveID)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `
		UPDATE integrations
		SET meta = jsonb_set(COALESCE(meta, '{}'::jsonb), '{is_notification_sender}', 'true')
		WHERE collective_id = $1 AND id = $2::uuid
		  AND kind = 'email' AND owner_scope = 'collective'
	`, collectiveID, integrationID)
	return err
}

// ListCalendarIntegrationsForPolling scans every collective's ical/caldav
// rows (calendar credentials are always partner-owned — a collective has no
// personal calendar) and decrypts each under its own workspace key.
func (s PgxStore) ListCalendarIntegrationsForPolling(ctx context.Context) ([]CalendarIntegrationRow, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, collective_id::text, partner_id::text, workspace_id, kind,
		       consecutive_poll_failures, credentials_encrypted, credentials_iv
		FROM integrations
		WHERE kind IN ('ical', 'caldav') AND owner_scope = 'partner'
		  AND `+UsableOwner+`
		LIMIT 2000
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []CalendarIntegrationRow
	for rows.Next() {
		var row CalendarIntegrationRow
		var wsID *uuid.UUID
		var ct, iv []byte
		if err := rows.Scan(&row.ID, &row.CollectiveID, &row.PartnerID, &wsID, &row.Kind,
			&row.ConsecutivePollFailures, &ct, &iv); err != nil {
			return nil, err
		}
		keyID, err := integrationKeyID(OwnerScopePartner, row.CollectiveID, wsID)
		if err != nil {
			continue
		}
		creds, err := s.decryptCreds(ctx, keyID, ct, iv)
		if err != nil {
			continue
		}
		row.Creds = creds
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s PgxStore) RecordPollResult(ctx context.Context, integrationID string, success bool) error {
	if success {
		_, err := s.Pool.Exec(ctx, `
			UPDATE integrations SET consecutive_poll_failures = 0, last_polled_at = now() WHERE id = $1::uuid
		`, integrationID)
		return err
	}
	_, err := s.Pool.Exec(ctx, `
		UPDATE integrations SET consecutive_poll_failures = consecutive_poll_failures + 1, last_polled_at = now()
		WHERE id = $1::uuid
	`, integrationID)
	return err
}

func (s PgxStore) HasLiveCalendarIntegration(ctx context.Context, collectiveID, partnerID string) (bool, error) {
	var found bool
	err := s.Pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM integrations
			WHERE collective_id = $1 AND partner_id = $2 AND owner_scope = 'partner'
			  AND kind IN ('ical', 'caldav')
			  AND `+UsableOwner+`
		)
	`, collectiveID, partnerID).Scan(&found)
	return found, err
}

func (s PgxStore) IntegrationHead(ctx context.Context, collectiveID, integrationID string) (IntegrationHead, bool, error) {
	var h IntegrationHead
	var partnerID *string
	err := s.Pool.QueryRow(ctx, `
		SELECT owner_scope, partner_id::text, kind, enabled_spines, display_name FROM integrations
		WHERE collective_id = $1 AND id = $2::uuid
	`, collectiveID, integrationID).Scan(&h.OwnerScope, &partnerID, &h.Kind, &h.EnabledSpines, &h.DisplayName)
	if errors.Is(err, pgx.ErrNoRows) {
		return IntegrationHead{}, false, nil
	}
	if err != nil {
		return IntegrationHead{}, false, err
	}
	if partnerID != nil {
		h.PartnerID = *partnerID
	}
	return h, true, nil
}
