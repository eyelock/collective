package main

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// conciergeSettingsView is a Partner's Concierge configuration plus the
// effective identity-primer text (ADR-0167): SystemPrompt if set, else the
// contractor_profiles bio, so callers get the graded fallback in one read.
type conciergeSettingsView struct {
	PartnerID       string `json:"partner_id"`
	SystemPrompt    string `json:"system_prompt"`
	ContextCacheTTL int    `json:"context_cache_ttl_seconds"`
	Bio             string `json:"bio"`
	EffectivePrimer string `json:"effective_primer"`
	UpdatedAt       string `json:"updated_at,omitempty"`
}

type conciergeSettingsStore interface {
	GetConciergeSettings(ctx context.Context, collectiveID, partnerID string) (conciergeSettingsView, error)
	UpsertConciergeSettings(ctx context.Context, collectiveID, partnerID, systemPrompt string, contextCacheTTL int) error
}

type pgxConciergeSettingsStore struct {
	pool *pgxpool.Pool
}

// GetConciergeSettings always resolves (a Partner who has never configured
// anything still gets defaults + their bio as the effective primer).
func (s pgxConciergeSettingsStore) GetConciergeSettings(ctx context.Context, collectiveID, partnerID string) (conciergeSettingsView, error) {
	var v conciergeSettingsView
	var updated *time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT p.id::text,
		       COALESCE(cs.system_prompt, ''),
		       COALESCE(cs.context_cache_ttl_seconds, 600),
		       COALESCE(cp.bio, ''),
		       cs.updated_at
		FROM partners p
		LEFT JOIN concierge_settings cs ON cs.partner_id = p.id
		LEFT JOIN contractor_profiles cp ON cp.partner_id = p.id
		WHERE p.collective_id = $1 AND p.id = $2
	`, collectiveID, partnerID).Scan(&v.PartnerID, &v.SystemPrompt, &v.ContextCacheTTL, &v.Bio, &updated)
	if err != nil {
		return conciergeSettingsView{}, err
	}
	if updated != nil {
		v.UpdatedAt = updated.UTC().Format(time.RFC3339)
	}
	if v.SystemPrompt != "" {
		v.EffectivePrimer = v.SystemPrompt
	} else {
		v.EffectivePrimer = v.Bio
	}
	return v, nil
}

func (s pgxConciergeSettingsStore) UpsertConciergeSettings(ctx context.Context, collectiveID, partnerID, systemPrompt string, contextCacheTTL int) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO concierge_settings (partner_id, system_prompt, context_cache_ttl_seconds, updated_at)
		VALUES ($1, $2, $3, now())
		ON CONFLICT (partner_id) DO UPDATE SET
		  system_prompt             = EXCLUDED.system_prompt,
		  context_cache_ttl_seconds = EXCLUDED.context_cache_ttl_seconds,
		  updated_at                = now()
	`, partnerID, systemPrompt, contextCacheTTL)
	return err
}
