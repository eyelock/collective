// Onboarding track — FR54.
//
//	GET  /v1/partners/{username}/onboarding  → {onboarding_track: "technical"|"non-technical"|null}
//	PATCH /v1/partners/{username}/onboarding → self-only; sets track
package main

import (
	"encoding/json"
	"net/http"
)

func (s *server) handleGetOnboarding(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	if s.requireCaller(w, r) == "" {
		return
	}
	partnerID, err := s.resolvePartnerByUsername(r.Context(), cid, r.PathValue("username"))
	if err != nil {
		respondJSON(w, http.StatusNotFound, errBody("partner not found"))
		return
	}
	var track *string
	if err := s.db.QueryRow(r.Context(),
		"SELECT onboarding_track FROM partners WHERE id = $1 AND collective_id = $2",
		partnerID, cid).Scan(&track); err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("query failed"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"onboarding_track": track})
}

type patchOnboardingRequest struct {
	Track string `json:"track"`
}

func (s *server) handlePatchOnboarding(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	partnerID, err := s.resolvePartnerByUsername(r.Context(), cid, r.PathValue("username"))
	if err != nil {
		respondJSON(w, http.StatusNotFound, errBody("partner not found"))
		return
	}
	if partnerID != caller {
		respondJSON(w, http.StatusForbidden, errBody("you can only update your own onboarding track"))
		return
	}
	var req patchOnboardingRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, errBody("invalid JSON"))
		return
	}
	if req.Track != "technical" && req.Track != "non-technical" {
		respondJSON(w, http.StatusBadRequest, errBody("track must be 'technical' or 'non-technical'"))
		return
	}
	if _, err := s.db.Exec(r.Context(),
		"UPDATE partners SET onboarding_track = $1 WHERE id = $2 AND collective_id = $3",
		req.Track, partnerID, cid); err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("update failed"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
