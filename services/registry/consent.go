// Consent management handlers (FR75, ADR-0056).
//
// Self-service endpoints on /v1/me — the caller can only ever address their own
// consent record; there is no username in the path to point elsewhere.
// No admin override — consent decisions are sovereign to the individual partner.
package main

import (
	"encoding/json"
	"net/http"

	"github.com/jackc/pgx/v5"
)

// GET /v1/me/consent
func (s *server) handleGetConsent(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	partnerID := caller // /v1/me/* — the target is the caller by construction
	status, err := s.consent.GetConsent(r.Context(), cid, partnerID)
	if err == pgx.ErrNoRows {
		respondJSON(w, http.StatusNotFound, errBody("partner not found"))
		return
	}
	if err != nil {
		s.logger.Error("get consent failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("query failed"))
		return
	}
	respondJSON(w, http.StatusOK, status)
}

type consentUpdateRequest struct {
	Preferences []struct {
		Basis   string `json:"basis"`
		Granted bool   `json:"granted"`
	} `json:"preferences"`
}

// PUT /v1/me/consent
func (s *server) handlePutConsent(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	partnerID := caller // /v1/me/* — the target is the caller by construction
	var req consentUpdateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, errBody("invalid JSON"))
		return
	}
	// Validate and apply each preference.
	validBases := map[string]bool{"analytics": true, "training": true}
	for _, p := range req.Preferences {
		if !validBases[p.Basis] {
			respondJSON(w, http.StatusBadRequest, errBody("unknown processing basis: "+p.Basis+"; must be analytics or training"))
			return
		}
	}
	for _, p := range req.Preferences {
		if err := s.consent.UpsertPreference(r.Context(), cid, partnerID, p.Basis, p.Granted); err != nil {
			s.logger.Error("upsert consent preference failed", "err", err, "basis", p.Basis)
			respondJSON(w, http.StatusInternalServerError, errBody("save failed"))
			return
		}
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
