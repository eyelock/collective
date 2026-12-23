// Concierge settings (ADR-0167) — how the Concierge should treat this
// Partner: a custom system-prompt override (falls back to the
// contractor_profiles bio when unset) and a tunable TTL for the my_context
// live-context cache. Genuinely self-only (unlike the marketplace-facing
// contractor profile, profiles.go, which any collective member may read) —
// so this is keyed off the caller's own identity, /v1/me/*, not a username
// path param (matches the /v1/me/introducer precedent, network.go).
package main

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
)

// GET /v1/me/concierge-settings
func (s *server) handleGetConciergeSettings(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	v, err := s.conciergeSettings.GetConciergeSettings(r.Context(), cid, caller)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, errBody("partner not found"))
		return
	}
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("query failed"))
		return
	}
	respondJSON(w, http.StatusOK, v)
}

type conciergeSettingsRequest struct {
	SystemPrompt    string `json:"system_prompt"`
	ContextCacheTTL int    `json:"context_cache_ttl_seconds"`
}

// PUT /v1/me/concierge-settings
func (s *server) handlePutConciergeSettings(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	var req conciergeSettingsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, errBody("invalid JSON"))
		return
	}
	ttl, err := validateContextCacheTTL(req.ContextCacheTTL)
	if err != nil {
		respondJSON(w, http.StatusBadRequest, errBody(err.Error()))
		return
	}
	if err := s.conciergeSettings.UpsertConciergeSettings(r.Context(), cid, caller, req.SystemPrompt, ttl); err != nil {
		s.logger.Error("upsert concierge settings failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("save failed"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// validateContextCacheTTL clamps to a sane range — a Partner can push it
// toward zero (effectively no caching) or up to an hour, but not further;
// this is a cache tuning knob, not a general-purpose durable setting.
func validateContextCacheTTL(seconds int) (int, error) {
	if seconds == 0 {
		return 600, nil
	}
	if seconds < 0 || seconds > 3600 {
		return 0, errors.New("context_cache_ttl_seconds must be between 0 and 3600")
	}
	return seconds, nil
}
