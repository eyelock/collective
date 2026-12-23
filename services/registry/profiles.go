// Contractor profiles (FR8) — availability, skills, contact, bio. Self-
// maintained: a contractor edits their own; any authenticated Partner in the
// collective may read one (that is how a Partner curates their network, FR6).
// Distinct from the listing Partner's private edge annotation (network.go).
package main

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
)

// GET /v1/partners/{username}/profile
func (s *server) handleGetProfile(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	if s.requireCaller(w, r) == "" {
		return
	}
	partnerID, err := s.resolvePartnerByUsername(r.Context(), cid, r.PathValue("username"))
	if err != nil {
		respondJSON(w, http.StatusNotFound, errBody("partner not found in this collective"))
		return
	}
	v, err := s.profiles.GetProfile(r.Context(), cid, partnerID)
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

type profileRequest struct {
	Availability string   `json:"availability"`
	Skills       []string `json:"skills"`
	Contact      string   `json:"contact"`
	Bio          string   `json:"bio"`
}

// PUT /v1/partners/{username}/profile — self-only (caller must be this partner).
func (s *server) handlePutProfile(w http.ResponseWriter, r *http.Request) {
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
		respondJSON(w, http.StatusNotFound, errBody("partner not found in this collective"))
		return
	}
	if partnerID != caller {
		respondJSON(w, http.StatusForbidden, errBody("you can only edit your own profile"))
		return
	}
	var req profileRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, errBody("invalid JSON"))
		return
	}
	avail, skills, contact, bio, err := validateProfile(req.Availability, req.Skills, req.Contact, req.Bio)
	if err != nil {
		respondJSON(w, http.StatusBadRequest, errBody(err.Error()))
		return
	}
	if err := s.profiles.UpsertProfile(r.Context(), cid, partnerID, avail, skills, contact, bio); err != nil {
		s.logger.Error("upsert profile failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("save failed"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
