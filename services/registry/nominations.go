// Partner-membership nominations (FR63). A Partner nominates an Associate in
// their network (membership:nominate @ workspace); a collective.admin approves
// or declines (membership:approve @ collective). Approval promotes the
// Associate to full Partner — full membership is a collective decision, never a
// single Partner's unilateral act (ADR-0044, mirroring ADR-0043).
package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/httpx"
)

type nominateRequest struct {
	Username  string `json:"username"`
	Rationale string `json:"rationale"`
}

// POST /v1/workspaces/{slug}/nominations
func (s *server) handleNominate(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	wsID := s.resolveWorkspaceOrNotFound(w, r, cid, r.PathValue("slug"))
	if wsID == "" {
		return
	}
	if !s.requirePermission(w, r, cid, caller, "membership:nominate", "workspace", wsID) {
		return
	}
	var req nominateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, errBody("invalid JSON"))
		return
	}
	rationale, err := cleanRationale(req.Rationale)
	if err != nil {
		respondJSON(w, http.StatusBadRequest, errBody(err.Error()))
		return
	}
	associateID, err := s.resolvePartnerByUsername(r.Context(), cid, strings.TrimSpace(req.Username))
	if err != nil {
		respondJSON(w, http.StatusNotFound, errBody("partner not found in this collective"))
		return
	}
	introducer, err := s.network.WorkspaceOwner(r.Context(), wsID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("owner lookup failed"))
		return
	}
	edge, err := s.network.EdgeByMember(r.Context(), cid, introducer, associateID)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusBadRequest, errBody("not a member of this network"))
		return
	}
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("edge lookup failed"))
		return
	}
	if ok, reason := canNominate(edge.Tier, edge.Status); !ok {
		respondJSON(w, http.StatusConflict, errBody(reason))
		return
	}
	id, err := s.nominations.CreateNomination(r.Context(), cid, associateID, caller, wsID, rationale)
	if err != nil {
		s.logger.Error("create nomination failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("nominate failed"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "nomination_id": id})
}

// GET /v1/nominations?status=pending — collective.admin review queue.
func (s *server) handleListNominations(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	if !s.requirePermission(w, r, cid, caller, "membership:approve", "collective", cid) {
		return
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	limit, offset := httpx.ParseLimitOffset(r)
	out, err := s.nominations.ListNominations(r.Context(), cid, status, limit+1, offset)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("query failed"))
		return
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
		next := r.URL.Query()
		next.Set("limit", strconv.Itoa(limit))
		next.Set("offset", strconv.Itoa(offset+limit))
		httpx.SetNextLink(w, r.URL.Path, next)
	}
	respondJSON(w, http.StatusOK, out)
}

// POST /v1/nominations/{id}/approve
func (s *server) handleApproveNomination(w http.ResponseWriter, r *http.Request) {
	cid, caller, nom, ok := s.requireNomination(w, r)
	if !ok {
		return
	}
	if ok, reason := canResolveNomination(nom.Status); !ok {
		respondJSON(w, http.StatusConflict, errBody(reason))
		return
	}
	workspaceID, err := s.nominations.Approve(r.Context(), cid, nom.ID, caller)
	if err != nil {
		s.logger.Error("approve nomination failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("approve failed"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "workspace_id": workspaceID, "tier": "partner"})
}

// POST /v1/nominations/{id}/decline
func (s *server) handleDeclineNomination(w http.ResponseWriter, r *http.Request) {
	cid, caller, nom, ok := s.requireNomination(w, r)
	if !ok {
		return
	}
	if ok, reason := canResolveNomination(nom.Status); !ok {
		respondJSON(w, http.StatusConflict, errBody(reason))
		return
	}
	if err := s.nominations.Decline(r.Context(), cid, nom.ID, caller); err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("decline failed"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// requireNomination resolves collective + caller, loads the nomination (scoped
// by collective), and requires membership:approve at the collective scope — the
// collective.admin authority that governs full membership.
func (s *server) requireNomination(w http.ResponseWriter, r *http.Request) (cid, caller string, nom nomination, ok bool) {
	cid = s.requireCollective(w, r)
	if cid == "" {
		return "", "", nomination{}, false
	}
	caller = s.requireCaller(w, r)
	if caller == "" {
		return "", "", nomination{}, false
	}
	if !s.requirePermission(w, r, cid, caller, "membership:approve", "collective", cid) {
		return "", "", nomination{}, false
	}
	nom, err := s.nominations.NominationByID(r.Context(), cid, r.PathValue("id"))
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, errBody("nomination not found"))
		return "", "", nomination{}, false
	}
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("lookup failed"))
		return "", "", nomination{}, false
	}
	return cid, caller, nom, true
}
