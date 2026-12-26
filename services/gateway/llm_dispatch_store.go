// llm_dispatch_store.go — the data seam for ADR-0119 §3 two-axis resolution:
// the collective's default (vendor, model) and the most-specific EXISTING key
// for a vendor. Keys live in the encrypted `integrations` table (ADR-0086/0097),
// so this rides the same store + decrypt path the channel adapters use — BYOK
// is a new credential kind family, not a new credential substrate.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/skills"
)

// llmAPIKeyField is the credential map key holding a vendor's API key. LLM
// integrations are credential-only (ADR-0119 §4) — this is their one secret.
const llmAPIKeyField = "api_key"

// pgxLLMDispatchStore is the LLM catalog/dispatch domain's own store,
// distinct from internal/integrations.PgxStore despite both querying the
// `integrations` table (ADR-0119 BYOK keys are stored as credential-only
// integration rows) — two Go types can't share methods across packages, and
// this domain (model catalog + key resolution, not yet its own Tier 2 slice)
// stays in package main while internal/integrations moves (ADR-0179 slice 4).
type pgxLLMDispatchStore struct {
	pool     *pgxpool.Pool
	keyStore skills.KeyStore
}

// integrationKeyID/decryptCreds duplicate internal/integrations' identically-
// named helpers (ADR-0179 Stage-0-style leaf duplication, zero domain logic
// beyond "which key encrypts this row") — this store needs its own copies
// since it can no longer share a Go type with that package's PgxStore.
func integrationKeyID(ownerScope, collectiveID string, workspaceID *uuid.UUID) (uuid.UUID, error) {
	if ownerScope == integrationOwnerCollective {
		return uuid.Parse(collectiveID)
	}
	if workspaceID == nil {
		return uuid.Nil, errors.New("partner-owned integration missing workspace id")
	}
	return *workspaceID, nil
}

func (s pgxLLMDispatchStore) decryptCreds(ctx context.Context, keyID uuid.UUID, ct, iv []byte) (map[string]string, error) {
	plaintext, err := skills.Decrypt(ctx, keyID, ct, iv, s.keyStore)
	if err != nil {
		return nil, err
	}
	var creds map[string]string
	if err := json.Unmarshal(plaintext, &creds); err != nil {
		return nil, err
	}
	return creds, nil
}

// LLMModel is one selectable (vendor, model) catalogue row (ADR-0119 §2) joined
// to its effective price-book rate (ADR-0117) — the display projection the web
// pickers and the Models rate-card table consume (never a raw model string).
// The rates are the latest effective $/MTok; Priced is false when no price-book
// row exists: the model can still be run, and its usage reads "no price set".
type LLMModel struct {
	ID            uuid.UUID `json:"id"`
	Vendor        string    `json:"vendor"`
	Model         string    `json:"model"`
	DisplayName   string    `json:"display_name"`
	ContextWindow int       `json:"context_window"`
	SupportsTools bool      `json:"supports_tools"`
	// Capability is "chat" or "embeddings"; Dimensions is the vector width of
	// an embedding model (0 for chat) — RAG wave 1, collective #991.
	Capability        string  `json:"capability"`
	Dimensions        int     `json:"dimensions"`
	InputPerMTok      float64 `json:"input_per_mtok"`
	OutputPerMTok     float64 `json:"output_per_mtok"`
	CacheReadPerMTok  float64 `json:"cache_read_per_mtok"`
	CacheWritePerMTok float64 `json:"cache_write_per_mtok"`
	Currency          string  `json:"currency"`
	Priced            bool    `json:"priced"`
	// Retirement (ADR-0149) — RetiredAt/Retired hide a model from future
	// selection without touching dispatch; ReplacementModelID is independent
	// of retired state (a successor may be pre-declared before retiring).
	RetiredAt          *time.Time `json:"retired_at,omitempty"`
	Retired            bool       `json:"retired"`
	ReplacementModelID *uuid.UUID `json:"replacement_model_id,omitempty"`
	ReplacementVendor  string     `json:"replacement_vendor,omitempty"`
	ReplacementModel   string     `json:"replacement_model,omitempty"`
	ReplacementDisplay string     `json:"replacement_display_name,omitempty"`
}

// ListLLMModelsOptions controls how much of the catalogue ListLLMModels
// returns. Zero value is selector-safe (today's behavior, unchanged).
type ListLLMModelsOptions struct {
	// IncludeRetired includes retired rows (with their replacement joined)
	// for the admin catalogue/rate-card views. Picker call sites leave this
	// false so retired models never appear as an option to freshly pick.
	IncludeRetired bool
	// IncludeEmbeddings includes embedding models (capability 'embeddings').
	// Chat pickers leave this false: an embedding model can't answer a prompt.
	IncludeEmbeddings bool
}

// llmDispatchStore resolves the per-collective config the dispatch resolver
// needs. A narrow seam (ADR-0030) so the resolver unit-tests with a fake.
type llmDispatchStore interface {
	// CollectiveLLMDefault returns the collective's default (vendor, model) —
	// the middle tier of the what-runs chain. found=false → no row / all-empty,
	// fall through to the platform default.
	CollectiveLLMDefault(ctx context.Context, collectiveID string) (vendor, model string, found bool, err error)
	// ResolveLLMKey returns the most-specific EXISTING vendor key for a caller
	// (who-pays axis): the caller's partner-owned key, else the collective's.
	// found=false → no integration row at either scope (resolver falls to the
	// platform env key). A row that exists with an empty/invalid key still
	// returns found=true: per ADR-0119 §6 a configured-but-broken key fails the
	// call honestly, it does not silently descend to the platform key.
	ResolveLLMKey(ctx context.Context, collectiveID, callerPartnerID, vendor string) (apiKey, keySource string, found bool, err error)
	// ListLLMModels returns catalogue rows (the picker source). The global
	// catalogue is platform-managed; a collective picks from it (§2). With
	// opts.IncludeRetired=false (selector-safe) it excludes retired rows.
	ListLLMModels(ctx context.Context, opts ListLLMModelsOptions) ([]LLMModel, error)
	// GetLLMModelByVendorModel resolves one (vendor, model) pair to its
	// catalogue row regardless of enabled/retired state — used to enrich a
	// free-text preferred_vendor/preferred_model pin display (ADR-0149).
	// found=false is expected (preferred_model is free text, not FK'd) and is
	// not an error.
	GetLLMModelByVendorModel(ctx context.Context, vendor, model string) (m LLMModel, found bool, err error)
	// EmbeddingModelInUse reports whether any dense index was built with the
	// catalogue model id — retiring such a model is refused (collective #991).
	EmbeddingModelInUse(ctx context.Context, id uuid.UUID) (bool, error)
	// SetModelRetired marks a catalogue model retired now (ADR-0149). Does not
	// touch any stored replacement pointer.
	SetModelRetired(ctx context.Context, id uuid.UUID) error
	// SetModelUnretired clears a catalogue model's retired state. Any stored
	// replacement pointer is left untouched.
	SetModelUnretired(ctx context.Context, id uuid.UUID) error
	// SetModelReplacement sets (or clears, replacementID == nil) a catalogue
	// model's replacement pointer. Usable on an active or retired row — a
	// successor may be pre-declared before the model is actually retired.
	SetModelReplacement(ctx context.Context, id uuid.UUID, replacementID *uuid.UUID) error
	// CreateLLMModel inserts a new catalogue row plus, when m.Priced, its
	// initial price-book rate, atomically — never a partial add. Without
	// m.Priced there is no price row (ADR-0119 §2 amendment). created=false
	// means (vendor,model)
	// already exists and nothing was written; that's a distinct action
	// (reprice/edit), not this one.
	CreateLLMModel(ctx context.Context, m LLMModel) (created bool, err error)
	// PlatformLLMDefault returns the platform-wide default (vendor, model) —
	// the llm_models row flagged is_platform_default, if any (ADR-0151), a new
	// tier between the collective default and the gateway's env-var floor
	// (ANTHROPIC_MODEL). found=false → no row flagged: fall through to the env
	// var, exactly as before this tier existed.
	PlatformLLMDefault(ctx context.Context) (vendor, model string, found bool, err error)
	// SetPlatformLLMDefault flags (vendor, model) as the platform default,
	// clearing any previous one first — the partial unique index guarantees
	// at most one is ever flagged. Empty vendor+model just clears the current
	// default (falls back to the env var). Returns an error if a non-empty
	// (vendor, model) doesn't match an existing catalogue row — the caller is
	// expected to have already validated it's an enabled model, matching the
	// collective/partner default handlers' existing pattern.
	SetPlatformLLMDefault(ctx context.Context, vendor, model string) error
	// SetCollectiveLLMDefault upserts the collective's default (vendor, model).
	SetCollectiveLLMDefault(ctx context.Context, collectiveID, vendor, model, updatedBy string) error
	// PartnerLLMDefault returns a partner's own default (vendor, model) — the
	// tier between the agent pin and the collective default (ADR-0119 §3).
	// found=false → no row / all-empty, fall through to the collective default.
	PartnerLLMDefault(ctx context.Context, partnerID string) (vendor, model string, found bool, err error)
	// SetPartnerLLMDefault upserts a partner's own default (vendor, model).
	SetPartnerLLMDefault(ctx context.Context, partnerID, vendor, model string) error
}

func (s pgxLLMDispatchStore) CollectiveLLMDefault(ctx context.Context, collectiveID string) (string, string, bool, error) {
	var vendor, model string
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(default_vendor, ''), COALESCE(default_model, '')
		FROM collective_llm_defaults
		WHERE collective_id = $1
	`, collectiveID).Scan(&vendor, &model)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	return vendor, model, vendor != "" || model != "", nil
}

func (s pgxLLMDispatchStore) PartnerLLMDefault(ctx context.Context, partnerID string) (string, string, bool, error) {
	var vendor, model string
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(default_vendor, ''), COALESCE(default_model, '')
		FROM partner_llm_defaults
		WHERE partner_id = $1
	`, partnerID).Scan(&vendor, &model)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	return vendor, model, vendor != "" || model != "", nil
}

func (s pgxLLMDispatchStore) SetPartnerLLMDefault(ctx context.Context, partnerID, vendor, model string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO partner_llm_defaults (partner_id, default_vendor, default_model, updated_at)
		VALUES ($1, $2, $3, now())
		ON CONFLICT (partner_id) DO UPDATE
		SET default_vendor = EXCLUDED.default_vendor,
		    default_model = EXCLUDED.default_model,
		    updated_at = now()
	`, partnerID, vendor, model)
	return err
}

func (s pgxLLMDispatchStore) ListLLMModels(ctx context.Context, opts ListLLMModelsOptions) ([]LLMModel, error) {
	// Each catalogue row joined to its latest effective price-book rate
	// (ADR-0117) and (ADR-0149) its replacement row, if any. LEFT JOIN LATERAL
	// so an unpriced model still lists (Priced=false); NUMERIC is cast to
	// float8 for a clean scan. The model match is the same exact-OR-base-alias-
	// prefix rule the ledger prices with (ADR-0117 amendment 2026-06-23) so a
	// catalogue row's displayed rate matches what its usage is actually billed
	// — catalogue models are undated today, so this is exact-match in practice
	// with exact always preferred. $1=IncludeRetired: false keeps this the
	// selector-safe list every picker relies on to never surface a retired model.
	rows, err := s.pool.Query(ctx, `
		SELECT m.id, m.vendor, m.model, m.display_name, m.context_window, m.supports_tools, m.capability, m.dimensions,
		       COALESCE(p.input_per_mtok, 0)::float8,
		       COALESCE(p.output_per_mtok, 0)::float8,
		       COALESCE(p.cache_read_per_mtok, 0)::float8,
		       COALESCE(p.cache_write_per_mtok, 0)::float8,
		       COALESCE(p.currency, 'USD'),
		       (p.effective_from IS NOT NULL) AS priced,
		       m.retired_at, m.replacement_model_id,
		       COALESCE(r.vendor, ''), COALESCE(r.model, ''), COALESCE(r.display_name, '')
		FROM llm_models m
		LEFT JOIN LATERAL (
			SELECT input_per_mtok, output_per_mtok, cache_read_per_mtok,
			       cache_write_per_mtok, currency, effective_from
			FROM llm_price_book
			WHERE vendor = m.vendor
			  AND (m.model = model OR m.model LIKE model || '-%')
			  AND effective_from <= now()
			ORDER BY (m.model = model) DESC, length(model) DESC, effective_from DESC
			LIMIT 1
		) p ON true
		LEFT JOIN llm_models r ON r.id = m.replacement_model_id
		WHERE m.enabled = true
		  AND ($1 OR m.retired_at IS NULL)
		  AND ($2 OR m.capability = 'chat')
		ORDER BY (m.retired_at IS NOT NULL), m.display_name
	`, opts.IncludeRetired, opts.IncludeEmbeddings)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LLMModel{}
	for rows.Next() {
		var m LLMModel
		if err := rows.Scan(&m.ID, &m.Vendor, &m.Model, &m.DisplayName, &m.ContextWindow, &m.SupportsTools, &m.Capability, &m.Dimensions,
			&m.InputPerMTok, &m.OutputPerMTok, &m.CacheReadPerMTok, &m.CacheWritePerMTok,
			&m.Currency, &m.Priced, &m.RetiredAt, &m.ReplacementModelID,
			&m.ReplacementVendor, &m.ReplacementModel, &m.ReplacementDisplay); err != nil {
			return nil, err
		}
		m.Retired = m.RetiredAt != nil
		out = append(out, m)
	}
	return out, rows.Err()
}

// GetLLMModelByVendorModel resolves one (vendor, model) pair regardless of
// enabled/retired state (ADR-0149) — backs the raw-text pin displays that
// aren't limited to the selectable catalogue.
func (s pgxLLMDispatchStore) GetLLMModelByVendorModel(ctx context.Context, vendor, model string) (LLMModel, bool, error) {
	var m LLMModel
	err := s.pool.QueryRow(ctx, `
		SELECT m.id, m.vendor, m.model, m.display_name, m.context_window, m.supports_tools, m.capability, m.dimensions,
		       COALESCE(p.input_per_mtok, 0)::float8,
		       COALESCE(p.output_per_mtok, 0)::float8,
		       COALESCE(p.cache_read_per_mtok, 0)::float8,
		       COALESCE(p.cache_write_per_mtok, 0)::float8,
		       COALESCE(p.currency, 'USD'),
		       (p.effective_from IS NOT NULL) AS priced,
		       m.retired_at, m.replacement_model_id,
		       COALESCE(r.vendor, ''), COALESCE(r.model, ''), COALESCE(r.display_name, '')
		FROM llm_models m
		LEFT JOIN LATERAL (
			SELECT input_per_mtok, output_per_mtok, cache_read_per_mtok,
			       cache_write_per_mtok, currency, effective_from
			FROM llm_price_book
			WHERE vendor = m.vendor
			  AND (m.model = model OR m.model LIKE model || '-%')
			  AND effective_from <= now()
			ORDER BY (m.model = model) DESC, length(model) DESC, effective_from DESC
			LIMIT 1
		) p ON true
		LEFT JOIN llm_models r ON r.id = m.replacement_model_id
		WHERE m.vendor = $1 AND m.model = $2
	`, vendor, model).Scan(&m.ID, &m.Vendor, &m.Model, &m.DisplayName, &m.ContextWindow, &m.SupportsTools, &m.Capability, &m.Dimensions,
		&m.InputPerMTok, &m.OutputPerMTok, &m.CacheReadPerMTok, &m.CacheWritePerMTok,
		&m.Currency, &m.Priced, &m.RetiredAt, &m.ReplacementModelID,
		&m.ReplacementVendor, &m.ReplacementModel, &m.ReplacementDisplay)
	if errors.Is(err, pgx.ErrNoRows) {
		return LLMModel{}, false, nil
	}
	if err != nil {
		return LLMModel{}, false, err
	}
	m.Retired = m.RetiredAt != nil
	return m, true, nil
}

// EmbeddingModelInUse reports whether any dense index was built with the
// catalogue model id (embedding_index_models); retiring such a model is refused.
func (s pgxLLMDispatchStore) EmbeddingModelInUse(ctx context.Context, id uuid.UUID) (bool, error) {
	var used bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM embedding_index_models WHERE llm_model_id = $1)`, id).Scan(&used)
	return used, err
}

// SetModelRetired marks a catalogue model retired now (ADR-0149). Does not
// touch replacement_model_id — retirement and replacement are independent.
func (s pgxLLMDispatchStore) SetModelRetired(ctx context.Context, id uuid.UUID) error {
	_, err := s.pool.Exec(ctx, `UPDATE llm_models SET retired_at = now() WHERE id = $1`, id)
	return err
}

// SetModelUnretired clears a catalogue model's retired state. Any stored
// replacement pointer is left untouched.
func (s pgxLLMDispatchStore) SetModelUnretired(ctx context.Context, id uuid.UUID) error {
	_, err := s.pool.Exec(ctx, `UPDATE llm_models SET retired_at = NULL WHERE id = $1`, id)
	return err
}

// SetModelReplacement sets or clears a catalogue model's replacement
// pointer, usable regardless of retired state.
func (s pgxLLMDispatchStore) SetModelReplacement(ctx context.Context, id uuid.UUID, replacementID *uuid.UUID) error {
	_, err := s.pool.Exec(ctx, `UPDATE llm_models SET replacement_model_id = $2 WHERE id = $1`, id, replacementID)
	return err
}

// CreateLLMModel — see llmDispatchStore. One transaction: the catalogue row
// and its price-book rate land together or not at all. If (vendor, model)
// already exists, the catalogue insert is a no-op (ON CONFLICT DO NOTHING)
// and the price insert is skipped entirely — creating never silently reprices
// an existing model.
func (s pgxLLMDispatchStore) CreateLLMModel(ctx context.Context, m LLMModel) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		INSERT INTO llm_models (vendor, model, display_name, supports_tools, context_window)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (vendor, model) DO NOTHING
	`, m.Vendor, m.Model, m.DisplayName, m.SupportsTools, m.ContextWindow)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}

	if m.Priced {
		currency := m.Currency
		if currency == "" {
			currency = "USD"
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO llm_price_book
			  (vendor, model, input_per_mtok, cache_write_per_mtok, cache_read_per_mtok, output_per_mtok, currency, effective_from)
			VALUES ($1, $2, $3, $4, $5, $6, $7, now())
		`, m.Vendor, m.Model, m.InputPerMTok, m.CacheWritePerMTok, m.CacheReadPerMTok, m.OutputPerMTok, currency); err != nil {
			return false, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// PlatformLLMDefault — see llmDispatchStore (ADR-0151). The partial unique
// index guarantees at most one row can ever be flagged, so LIMIT 1 is a
// belt-and-braces formality, not load-bearing.
func (s pgxLLMDispatchStore) PlatformLLMDefault(ctx context.Context) (string, string, bool, error) {
	var vendor, model string
	err := s.pool.QueryRow(ctx, `
		SELECT vendor, model FROM llm_models WHERE is_platform_default LIMIT 1
	`).Scan(&vendor, &model)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	return vendor, model, true, nil
}

// SetPlatformLLMDefault — see llmDispatchStore. Clear-then-set in one
// transaction: the partial unique index would otherwise reject setting a new
// default while the old one is still flagged.
func (s pgxLLMDispatchStore) SetPlatformLLMDefault(ctx context.Context, vendor, model string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `UPDATE llm_models SET is_platform_default = false WHERE is_platform_default`); err != nil {
		return err
	}
	if vendor != "" || model != "" {
		tag, err := tx.Exec(ctx, `UPDATE llm_models SET is_platform_default = true WHERE vendor = $1 AND model = $2`, vendor, model)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("no catalogue model %s/%s to set as the platform default", vendor, model)
		}
	}
	return tx.Commit(ctx)
}

func (s pgxLLMDispatchStore) SetCollectiveLLMDefault(ctx context.Context, collectiveID, vendor, model, updatedBy string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO collective_llm_defaults (collective_id, default_vendor, default_model, updated_by, updated_at)
		VALUES ($1, $2, $3, NULLIF($4, '')::uuid, now())
		ON CONFLICT (collective_id) DO UPDATE
		SET default_vendor = EXCLUDED.default_vendor,
		    default_model = EXCLUDED.default_model,
		    updated_by = EXCLUDED.updated_by,
		    updated_at = now()
	`, collectiveID, vendor, model, updatedBy)
	return err
}

func (s pgxLLMDispatchStore) ResolveLLMKey(ctx context.Context, collectiveID, callerPartnerID, vendor string) (string, string, bool, error) {
	// Partner-owned (caller's BYOK) wins over the collective key (ADR-0119 §3).
	if callerPartnerID != "" {
		key, found, err := s.llmKeyAtScope(ctx, collectiveID, vendor, integrationOwnerPartner, callerPartnerID)
		if err != nil || found {
			return key, keySourcePartner, found, err
		}
	}
	key, found, err := s.llmKeyAtScope(ctx, collectiveID, vendor, integrationOwnerCollective, "")
	if err != nil || found {
		return key, keySourceCollective, found, err
	}
	return "", "", false, nil
}

// llmKeyAtScope returns the decrypted api_key of the one vendor integration at
// the given scope (kind = vendor). Decrypts under the row's own key
// (workspace key for partner rows, collective key for collective rows).
func (s pgxLLMDispatchStore) llmKeyAtScope(ctx context.Context, collectiveID, vendor, ownerScope, partnerID string) (string, bool, error) {
	var (
		query string
		args  []any
	)
	if ownerScope == integrationOwnerPartner {
		query = `
			SELECT owner_scope, workspace_id, credentials_encrypted, credentials_iv
			FROM integrations
			WHERE collective_id = $1 AND kind = $2 AND owner_scope = 'partner' AND partner_id = $3
			  AND EXISTS (SELECT 1 FROM partners p WHERE p.id = integrations.partner_id AND p.deactivated_at IS NULL)
			ORDER BY created_at
			LIMIT 1`
		args = []any{collectiveID, vendor, partnerID}
	} else {
		query = `
			SELECT owner_scope, workspace_id, credentials_encrypted, credentials_iv
			FROM integrations
			WHERE collective_id = $1 AND kind = $2 AND owner_scope = 'collective'
			ORDER BY created_at
			LIMIT 1`
		args = []any{collectiveID, vendor}
	}
	var os string
	var wsID *uuid.UUID
	var ct, iv []byte
	if err := s.pool.QueryRow(ctx, query, args...).Scan(&os, &wsID, &ct, &iv); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		return "", false, err
	}
	keyID, err := integrationKeyID(os, collectiveID, wsID)
	if err != nil {
		return "", false, err
	}
	creds, err := s.decryptCreds(ctx, keyID, ct, iv)
	if err != nil {
		return "", false, err
	}
	return creds[llmAPIKeyField], true, nil
}
