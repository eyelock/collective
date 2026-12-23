// Consent preferences store (FR75, ADR-0056).
package main

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// consentBasis is one processing category the platform may hold data under.
type consentBasis struct {
	Basis       string `json:"basis"`
	Description string `json:"description"`
	Mandatory   bool   `json:"mandatory"`
	Granted     bool   `json:"granted"`
}

// dataHeld is a summary of what interaction data the platform holds for a partner.
type dataHeld struct {
	InteractionCount    int64   `json:"interaction_count"`
	EarliestInteraction *string `json:"earliest_interaction,omitempty"`
	HasProfile          bool    `json:"has_profile"`
	HasUsageAggregates  bool    `json:"has_usage_aggregates"`
}

// consentStatus is the full GET response for a partner's consent record.
type consentStatus struct {
	PartnerID       string         `json:"partner_id"`
	Username        string         `json:"username"`
	DataHeld        dataHeld       `json:"data_held"`
	ProcessingBases []consentBasis `json:"processing_bases"`
	LastUpdated     *string        `json:"last_updated,omitempty"`
}

type consentStore interface {
	// GetConsent returns the partner's current consent status including a data
	// inventory and the per-basis grant/withdraw flags.
	GetConsent(ctx context.Context, collectiveID, partnerID string) (consentStatus, error)
	// UpsertPreference sets a single processing-basis preference for the partner.
	UpsertPreference(ctx context.Context, collectiveID, partnerID, basis string, granted bool) error
}

type pgxConsentStore struct {
	pool *pgxpool.Pool
}

// staticBases are the two opt-out-able bases; service_delivery is mandatory and
// added in code only.
var staticBases = []struct {
	basis       string
	description string
}{
	{"analytics", "Aggregate platform usage statistics used to improve performance"},
	{"training", "Your preference is recorded. The platform has no training pipeline, and the setting does not change what an outside service does with content sent to it"},
}

func (s pgxConsentStore) GetConsent(ctx context.Context, collectiveID, partnerID string) (consentStatus, error) {
	// 1. Partner identity.
	var status consentStatus
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, username
		FROM partners
		WHERE collective_id = $1 AND id = $2
	`, collectiveID, partnerID).Scan(&status.PartnerID, &status.Username)
	if err != nil {
		return consentStatus{}, err
	}

	// 2. Data-held summary: count interactions where this partner is caller OR
	//    the owning agent's operator, and the earliest timestamp.
	var count int64
	var earliest *time.Time
	_ = s.pool.QueryRow(ctx, `
		SELECT COUNT(*), MIN(occurred_at)
		FROM interactions
		WHERE collective_id = $1
		  AND (caller_partner = $2 OR owner_partner = $2)
	`, collectiveID, partnerID).Scan(&count, &earliest)
	status.DataHeld.InteractionCount = count
	if earliest != nil {
		ts := earliest.UTC().Format(time.RFC3339)
		status.DataHeld.EarliestInteraction = &ts
	}

	// 3. Check for a contractor_profiles row (has_profile).
	var profileCount int64
	_ = s.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM contractor_profiles
		WHERE partner_id = $1
	`, partnerID).Scan(&profileCount)
	status.DataHeld.HasProfile = profileCount > 0

	// 4. Check usage_aggregates (the partner can appear as caller or owner).
	var usageCount int64
	_ = s.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM usage_aggregates
		WHERE collective_id = $1 AND (caller_partner = $2 OR owner_partner = $2)
	`, collectiveID, partnerID).Scan(&usageCount)
	status.DataHeld.HasUsageAggregates = usageCount > 0

	// 5. Fetch stored preferences (absent = default granted=true).
	rows, err := s.pool.Query(ctx, `
		SELECT processing_basis, granted
		FROM consent_preferences
		WHERE partner_id = $1
	`, partnerID)
	if err != nil {
		return consentStatus{}, err
	}
	prefs := map[string]bool{}
	var lastUpdated *time.Time
	_ = s.pool.QueryRow(ctx, `
		SELECT MAX(recorded_at) FROM consent_preferences WHERE partner_id = $1
	`, partnerID).Scan(&lastUpdated)
	for rows.Next() {
		var basis string
		var granted bool
		if err := rows.Scan(&basis, &granted); err == nil {
			prefs[basis] = granted
		}
	}
	rows.Close()

	if lastUpdated != nil {
		ts := lastUpdated.UTC().Format(time.RFC3339)
		status.LastUpdated = &ts
	}

	// 6. Build processing_bases: mandatory service_delivery first, then opt-outs.
	status.ProcessingBases = []consentBasis{
		{
			Basis:       "service_delivery",
			Description: "Processing necessary to deliver platform services (cannot be withdrawn while account is active)",
			Mandatory:   true,
			Granted:     true,
		},
	}
	for _, b := range staticBases {
		granted := true // default opt-in
		if v, ok := prefs[b.basis]; ok {
			granted = v
		}
		status.ProcessingBases = append(status.ProcessingBases, consentBasis{
			Basis:       b.basis,
			Description: b.description,
			Mandatory:   false,
			Granted:     granted,
		})
	}

	return status, nil
}

func (s pgxConsentStore) UpsertPreference(ctx context.Context, collectiveID, partnerID, basis string, granted bool) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO consent_preferences (partner_id, collective_id, processing_basis, granted, recorded_at)
		VALUES ($1, $2, $3, $4, now())
		ON CONFLICT (partner_id, processing_basis) DO UPDATE SET
		  granted     = EXCLUDED.granted,
		  recorded_at = now()
	`, partnerID, collectiveID, basis, granted)
	return err
}
