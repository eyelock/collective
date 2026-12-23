// Concierge settings (ADR-0167) — the "Concierge" tab on /profile: a custom
// system-prompt override (falls back to the contractor-profile bio when
// unset) and a tunable TTL for the my_context live-context cache. Self-only,
// distinct from the marketplace-facing contractor profile (handlers_network.go).
package main

import (
	"encoding/json"
	"net/http"
	"strconv"
)

// POST /profile/concierge-settings
func (s *server) handleConciergeSettingsUpdate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_ = r.ParseForm()
	ttl, err := strconv.Atoi(r.FormValue("context_cache_ttl_seconds"))
	if err != nil || ttl < 0 {
		ttl = 600
	}
	body, _ := json.Marshal(map[string]any{
		"system_prompt":             r.FormValue("system_prompt"),
		"context_cache_ttl_seconds": ttl,
	})
	resp, status, err := s.registryCall(r.Context(), sess, http.MethodPut, "/v1/me/concierge-settings", body)
	if err != nil {
		http.Redirect(w, r, "/profile?tab=concierge&notice=save+failed", http.StatusSeeOther)
		return
	}
	if status != http.StatusOK {
		http.Error(w, string(resp), status)
		return
	}
	http.Redirect(w, r, "/profile?tab=concierge&notice=saved", http.StatusSeeOther)
}

// handleImproveConciergePromptWeb calls the gateway improve endpoint and
// renders the (unranked — ADR-0167) candidate list fragment.
//
// POST /profile/concierge-settings/improve
func (s *server) handleImproveConciergePromptWeb(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	body, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/me/concierge-settings/improve", nil)
	if err != nil || status >= 500 {
		s.renderFragment(w, "fragment_improve_concierge_prompt", map[string]any{"Error": "Couldn't reach the Concierge improve engine."})
		return
	}
	if status >= 400 {
		s.renderFragment(w, "fragment_improve_concierge_prompt", map[string]any{"Error": evalErrorText(body)})
		return
	}
	var resp struct {
		Candidates []string `json:"candidates"`
	}
	_ = json.Unmarshal(body, &resp)
	s.renderFragment(w, "fragment_improve_concierge_prompt", map[string]any{
		"Candidates": resp.Candidates,
	})
}
