// Member offboarding internal endpoints (ADR-0142). Called by the gateway
// after it has handled the Keycloak side. Auth is call-token only, checked in
// each handler (the middleware lets /v1/internal/ through): a collective-signed
// call-token whose audience names the one action being called, whose
// caller_partner_id equals the {partner_id} in the path, and whose
// collective_id equals the one in the body (ADR-0014). Never publicly routable (ADR-0031 invariant 4).
//
//	POST   /v1/internal/members/{partner_id}/deactivate  — stamp deactivated_at + audit
//	POST   /v1/internal/members/{partner_id}/reactivate  — clear deactivated_at + audit
//	DELETE /v1/internal/members/{partner_id}             — hard delete (history-gated) + audit
//
// All require collective_id and actor_partner in the request body (forwarded
// from the caller's JWT claim by the gateway). Deactivate also requires
// reason_category, one of the values libs/offboard accepts; reason_note is
// optional.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/eyelock/collective/libs/offboard"
)

// The call-token `aud` values, one per offboard write; the gateway mints them
// (services/gateway/registry_client.go).
const (
	offboardDeactivateAudience = "collective:internal/offboard/deactivate"
	offboardReactivateAudience = "collective:internal/offboard/reactivate"
	offboardPurgeAudience      = "collective:internal/offboard/purge"
)

// verifyOffboardCallToken authenticates an internal offboard write against the
// action's audience and the member in the path, and returns the token's
// collective id, or "" after writing the denial.
func (s *server) verifyOffboardCallToken(w http.ResponseWriter, r *http.Request, audience string) string {
	if s.callTokens == nil {
		respondJSON(w, http.StatusUnauthorized, map[string]string{"status": "denied", "reason": "internal auth unavailable"})
		return ""
	}
	raw := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	claims, ok := s.callTokens.VerifyCallToken(r, raw, audience)
	if !ok || claims.CollectiveID == "" {
		respondJSON(w, http.StatusUnauthorized, map[string]string{"status": "denied", "reason": "internal service auth failed"})
		return ""
	}
	if claims.CallerPartnerID == "" || claims.CallerPartnerID != r.PathValue("partner_id") {
		respondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "member mismatch"})
		return ""
	}
	return claims.CollectiveID
}

// sameOffboardCollective reports whether the body names the token's collective,
// writing the denial when it does not.
func sameOffboardCollective(w http.ResponseWriter, tokenCollective, bodyCollective string) bool {
	if tokenCollective != bodyCollective {
		respondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "collective mismatch"})
		return false
	}
	return true
}

type memberOffboardRequest struct {
	CollectiveID   string `json:"collective_id"`
	ActorPartnerID string `json:"actor_partner_id"`
	ReasonCategory string `json:"reason_category,omitempty"`
	ReasonNote     string `json:"reason_note,omitempty"`
}

// POST /v1/internal/members/{partner_id}/deactivate
func (s *server) handleInternalDeactivateMember(w http.ResponseWriter, r *http.Request) {
	cid := s.verifyOffboardCallToken(w, r, offboardDeactivateAudience)
	if cid == "" {
		return
	}
	partnerID := r.PathValue("partner_id")
	var req memberOffboardRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.CollectiveID == "" || req.ActorPartnerID == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "collective_id and actor_partner_id required"})
		return
	}
	if req.ReasonCategory == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "reason_category required"})
		return
	}
	if !offboard.ValidDeactivationReason(req.ReasonCategory) {
		respondJSON(w, http.StatusBadRequest, map[string]string{
			"status":  "error",
			"reason":  "unknown_reason_category",
			"message": offboard.UnknownDeactivationReasonMessage(),
		})
		return
	}
	if !sameOffboardCollective(w, cid, req.CollectiveID) {
		return
	}
	if err := s.partnerDB.DeactivateMember(r.Context(), req.CollectiveID, partnerID, req.ActorPartnerID); err != nil {
		if errors.Is(err, errAlreadyDeactivated) {
			respondJSON(w, http.StatusConflict, map[string]string{"status": "error", "reason": "already_deactivated"})
			return
		}
		if errors.Is(err, errLastPlatformAdmin) {
			respondJSON(w, http.StatusUnprocessableEntity, map[string]string{"status": "error", "reason": "last_platform_admin"})
			return
		}
		s.logger.Error("deactivate member failed", "err", err, "partner", partnerID)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "deactivate failed"})
		return
	}
	if err := s.emitMemberStatusChange(r.Context(), req.CollectiveID, partnerID, req.ActorPartnerID, "deactivated", req.ReasonCategory, req.ReasonNote); err != nil {
		s.logger.Error("member status change audit failed", "err", err, "partner", partnerID)
		// Non-fatal: deactivation succeeded; log the audit failure but don't roll back.
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// POST /v1/internal/members/{partner_id}/reactivate
func (s *server) handleInternalReactivateMember(w http.ResponseWriter, r *http.Request) {
	cid := s.verifyOffboardCallToken(w, r, offboardReactivateAudience)
	if cid == "" {
		return
	}
	partnerID := r.PathValue("partner_id")
	var req memberOffboardRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.CollectiveID == "" || req.ActorPartnerID == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "collective_id and actor_partner_id required"})
		return
	}
	if !sameOffboardCollective(w, cid, req.CollectiveID) {
		return
	}
	if err := s.partnerDB.ReactivateMember(r.Context(), req.CollectiveID, partnerID); err != nil {
		if errors.Is(err, errNotDeactivated) {
			respondJSON(w, http.StatusConflict, map[string]string{"status": "error", "reason": "not_deactivated"})
			return
		}
		s.logger.Error("reactivate member failed", "err", err, "partner", partnerID)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "reactivate failed"})
		return
	}
	if err := s.emitMemberStatusChange(r.Context(), req.CollectiveID, partnerID, req.ActorPartnerID, "reactivated", "", ""); err != nil {
		s.logger.Error("member status change audit failed", "err", err, "partner", partnerID)
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// DELETE /v1/internal/members/{partner_id}
func (s *server) handleInternalPurgeMember(w http.ResponseWriter, r *http.Request) {
	cid := s.verifyOffboardCallToken(w, r, offboardPurgeAudience)
	if cid == "" {
		return
	}
	partnerID := r.PathValue("partner_id")
	var req memberOffboardRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.CollectiveID == "" || req.ActorPartnerID == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "collective_id and actor_partner_id required"})
		return
	}
	if !sameOffboardCollective(w, cid, req.CollectiveID) {
		return
	}
	if err := s.partnerDB.PurgeMember(r.Context(), req.CollectiveID, partnerID); err != nil {
		if errors.Is(err, errPurgeBlockedHistory) {
			respondJSON(w, http.StatusConflict, map[string]string{"status": "error", "reason": "history_exists"})
			return
		}
		if errors.Is(err, errLastPlatformAdmin) {
			respondJSON(w, http.StatusUnprocessableEntity, map[string]string{"status": "error", "reason": "last_platform_admin"})
			return
		}
		s.logger.Error("purge member failed", "err", err, "partner", partnerID)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "purge failed"})
		return
	}
	if err := s.emitMemberStatusChange(r.Context(), req.CollectiveID, partnerID, req.ActorPartnerID, "purged", "", ""); err != nil {
		s.logger.Error("member status change audit failed", "err", err, "partner", partnerID)
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// emitMemberStatusChange writes a member.deactivated/reactivated/purged outbox
// event and inserts a member_status_changes row. The outbox insert is best-effort
// (the DB mutation already succeeded); failures are logged but not fatal.
func (s *server) emitMemberStatusChange(ctx context.Context, collectiveID, targetPartnerID, actorPartnerID, action, reasonCategory, reasonNote string) error {
	payload := map[string]any{
		"target_partner_id": targetPartnerID,
		"actor_partner_id":  actorPartnerID,
		"action":            action,
	}
	if reasonCategory != "" {
		payload["reason_category"] = reasonCategory
	}
	if reasonNote != "" {
		payload["reason_note"] = reasonNote
	}

	tx, err := s.txBegin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := emitOutbox(ctx, tx, collectiveID, "member."+action, payload); err != nil {
		return err
	}

	var reasonCatSQL, reasonNoteSQL *string
	if reasonCategory != "" {
		reasonCatSQL = &reasonCategory
	}
	if reasonNote != "" {
		reasonNoteSQL = &reasonNote
	}
	// id::text=$1, not id=$1::uuid: Postgres types $1 from its first use, so a
	// ::uuid there made slug=$1 a text = uuid comparison that failed every call.
	_, err = tx.Exec(ctx, `
		INSERT INTO member_status_changes
			(collective_id, target_partner, actor_partner, action, reason_category, reason_note)
		VALUES
			((SELECT id FROM collectives WHERE id::text=$1 OR slug=$1), $2::uuid, $3::uuid,
			 $4::member_offboard_action, $5::member_deactivation_reason, $6)
	`, collectiveID, targetPartnerID, actorPartnerID, action, reasonCatSQL, reasonNoteSQL)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
