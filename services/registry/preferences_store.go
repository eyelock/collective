// Partner-level preferences store (Phase 5 C3, ADR-0080).
//
// A per-partner namespaced KV for UI/session state that should follow the person
// across devices and sessions. Mirrors consent_preferences (ADR-0056): partner-owned,
// self-only, collective-scoped. The valid key set + per-key value shape are enforced
// in the handler (preferences.go), not the schema — adding a key is a one-line change
// there with no migration.
package main

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5/pgxpool"
)

type preferenceStore interface {
	// GetPreferences returns every stored key for the partner as a key→raw-JSON
	// map. Absent keys are simply not present; the caller applies defaults.
	GetPreferences(ctx context.Context, collectiveID, partnerID string) (map[string]json.RawMessage, error)
	// UpsertPreference sets one key's value (raw JSON, already shape-validated by
	// the handler) for the partner.
	UpsertPreference(ctx context.Context, collectiveID, partnerID, key string, value json.RawMessage) error
}

type pgxPreferenceStore struct {
	pool *pgxpool.Pool
}

func (s pgxPreferenceStore) GetPreferences(ctx context.Context, collectiveID, partnerID string) (map[string]json.RawMessage, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT key, value
		FROM partner_preferences
		WHERE collective_id = $1 AND partner_id = $2
	`, collectiveID, partnerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]json.RawMessage{}
	for rows.Next() {
		var key string
		var value []byte
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		out[key] = json.RawMessage(value)
	}
	return out, rows.Err()
}

func (s pgxPreferenceStore) UpsertPreference(ctx context.Context, collectiveID, partnerID, key string, value json.RawMessage) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO partner_preferences (partner_id, collective_id, key, value, updated_at)
		VALUES ($1, $2, $3, $4, now())
		ON CONFLICT (partner_id, key) DO UPDATE SET
		  value      = EXCLUDED.value,
		  updated_at = now()
	`, partnerID, collectiveID, key, []byte(value))
	return err
}
