// The internal visibility reads (ADR-0099 §4).
//
//	GET /v1/internal/members/{id}/standing            → {"standing": "partner"|"associate"|"former"}
//	GET /v1/internal/members/{viewer}/visible/{target} → {"visible": bool}
//
// One front door so the gateway's initiation guard and forum tier gate ask the
// registry — the relationship data's owner — instead of hand-rolling SQL
// (the ADR-0089 discipline). Auth is call-token only, mirroring
// party_internal.go: the caller presents a collective-signed call-token for the
// visibility audience; collective_id comes from the verified token, never a
// query param (ADR-0014 tenant isolation). Never publicly routable
// (ADR-0031 invariant 4).
package main

import (
	"net/http"
	"strings"

	"github.com/google/uuid"
)

// internalVisibilityAudience is the call-token `aud` for the visibility reads.
const internalVisibilityAudience = "collective:internal/visibility"

// verifyVisibilityCallToken authenticates an internal visibility read and
// returns the collective id, or "" after writing the denial.
func (s *server) verifyVisibilityCallToken(w http.ResponseWriter, r *http.Request) string {
	if s.callTokens == nil {
		respondJSON(w, http.StatusUnauthorized, map[string]string{"status": "denied", "reason": "internal auth unavailable"})
		return ""
	}
	raw := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	claims, ok := s.callTokens.VerifyCallToken(r, raw, internalVisibilityAudience)
	if !ok {
		respondJSON(w, http.StatusUnauthorized, map[string]string{"status": "denied", "reason": "internal service auth failed"})
		return ""
	}
	return claims.CollectiveID
}

// handleInternalStanding reports a member's ADR-0099 standing.
func (s *server) handleInternalStanding(w http.ResponseWriter, r *http.Request) {
	cid := s.verifyVisibilityCallToken(w, r)
	if cid == "" {
		return
	}
	id := r.PathValue("id")
	if _, err := uuid.Parse(id); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid member id"})
		return
	}
	standing, err := s.visibility.Standing(r.Context(), cid, id)
	if err != nil {
		s.logger.Error("internal standing read failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "resolution failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"standing": standing})
}

// handleInternalVisibleTo reports whether target is openable to viewer.
func (s *server) handleInternalVisibleTo(w http.ResponseWriter, r *http.Request) {
	cid := s.verifyVisibilityCallToken(w, r)
	if cid == "" {
		return
	}
	viewer, target := r.PathValue("viewer"), r.PathValue("target")
	if _, err := uuid.Parse(viewer); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid viewer id"})
		return
	}
	if _, err := uuid.Parse(target); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid target id"})
		return
	}
	visible, err := s.visibility.VisibleTo(r.Context(), cid, viewer, target)
	if err != nil {
		s.logger.Error("internal visibility read failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "resolution failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"visible": visible})
}
