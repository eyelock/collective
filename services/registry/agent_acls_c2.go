// Wave 1 C2 — Security & access controls UX.
//
// Four endpoints that make ACL state visible and demonstrable without
// touching the configuration:
//
//	POST /v1/agents/{id}/acls/preview     — diff vs current for a proposed set
//	GET  /v1/agents/{id}/acls/effective   — flat list of (Partner, level, reason)
//	GET  /v1/agents/{id}/acls/history     — audit trail from acl_changes
//	POST /v1/agents/{id}/access/test      — explained decision for a (caller) pair
//
// The /access/test endpoint is the explained variant of the Phase 1
// /v1/agents/{id}/access (the gateway's hot path), used by the Live test UI
// panel. Distinct from acls/* because access/* answers decision questions
// — see [phase-2 plan] for the noun split.
package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/httpx"
)

// ---- Helpers shared by C2 endpoints ----------------------------------------

// agentMeta loads the owner_partner + workspace_id for an agent, scoped by
// collective. Returns pgx.ErrNoRows if absent.
func (s *server) agentMeta(r *http.Request, cid, agentID string) (ownerPartner, workspaceID string, err error) {
	return s.acl.AgentMeta(r.Context(), cid, agentID)
}

// listCollectivePartners returns all (id, username) pairs in a collective.
// Used by /acls/effective to project a decision for every Partner.
func (s *server) listCollectivePartners(r *http.Request, cid string) ([]partnerRef, error) {
	return s.acl.ListCollectivePartners(r.Context(), cid)
}

// loadACLRows fetches the current ACL set as the decideAccess-friendly shape.
func (s *server) loadACLRows(r *http.Request, cid, agentID string) ([]ACLRow, error) {
	return s.acl.LoadACLRows(r.Context(), cid, agentID)
}

// ---- POST /v1/agents/{id}/acls/preview --------------------------------------

type aclDiffRow struct {
	PartnerID    string `json:"partner_id"`
	Username     string `json:"username"`
	BeforeLevel  string `json:"before_level"` // "denied" if no row matched
	AfterLevel   string `json:"after_level"`
	BeforeReason string `json:"before_reason"`
	AfterReason  string `json:"after_reason"`
	Changed      bool   `json:"changed"` // true iff before_level != after_level
}

type previewResponse struct {
	AgentID string       `json:"agent_id"`
	Diff    []aclDiffRow `json:"diff"`
}

// handlePreviewACLs computes what would change if a proposed ACL set were
// saved. Does NOT mutate anything.
func (s *server) handlePreviewACLs(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	agentID := r.PathValue("id")
	if _, err := uuid.Parse(agentID); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid agent_id"})
		return
	}
	owner, wsID, err := s.agentMeta(r, cid, agentID)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return
	}
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	if !s.requirePermission(w, r, cid, caller, "agent:acl_edit", "workspace", wsID) {
		return
	}
	var req putACLsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}

	current, err := s.loadACLRows(r, cid, agentID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "load current failed"})
		return
	}
	proposed := make([]ACLRow, len(req.ACLs))
	for i, row := range req.ACLs {
		proposed[i] = ACLRow(row)
	}

	partners, err := s.listCollectivePartners(r, cid)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "partner list failed"})
		return
	}

	respondJSON(w, http.StatusOK, previewResponse{AgentID: agentID, Diff: buildACLDiff(current, proposed, partners, owner)})
}

// ---- GET /v1/agents/{id}/acls/effective -------------------------------------

type effectiveRow struct {
	PartnerID string `json:"partner_id"`
	Username  string `json:"username"`
	Level     string `json:"level"`
	Reason    string `json:"reason"`
	Allowed   bool   `json:"allowed"`
}

// handleEffectiveACLs returns the (Partner, level, reason) projection over
// the current ACL state. Phase 2 lists every Partner in the collective —
// Phase 3 will need pagination once workspaces have many members.
func (s *server) handleEffectiveACLs(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	agentID := r.PathValue("id")
	if _, err := uuid.Parse(agentID); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid agent_id"})
		return
	}
	owner, wsID, err := s.agentMeta(r, cid, agentID)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return
	}
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	if !s.requirePermission(w, r, cid, caller, "workspace:read", "workspace", wsID) {
		return
	}

	rows, err := s.loadACLRows(r, cid, agentID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "acl load failed"})
		return
	}
	partners, err := s.listCollectivePartners(r, cid)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "partner list failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"agent_id": agentID, "effective": buildEffective(rows, partners, owner)})
}

// ---- GET /v1/agents/{id}/acls/history ---------------------------------------

type historyEntry struct {
	ID                string   `json:"id"`
	ChangedAt         string   `json:"changed_at"`
	ChangedByID       string   `json:"changed_by_id"`
	ChangedByUsername string   `json:"changed_by_username"`
	Reason            string   `json:"reason"`
	BeforeSnapshot    []aclRow `json:"before_snapshot"`
	AfterSnapshot     []aclRow `json:"after_snapshot"`
}

// handleACLHistory returns the audit trail for an agent's ACL changes,
// most recent first, paginated (ADR-0139).
func (s *server) handleACLHistory(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	agentID := r.PathValue("id")
	if _, err := uuid.Parse(agentID); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid agent_id"})
		return
	}
	_, wsID, err := s.agentMeta(r, cid, agentID)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return
	}
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	if !s.requirePermission(w, r, cid, caller, "workspace:read", "workspace", wsID) {
		return
	}
	limit, offset := httpx.ParseLimitOffset(r)
	out, err := s.acl.ACLHistory(r.Context(), cid, agentID, limit+1, offset)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "history query failed"})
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

// ---- POST /v1/agents/{id}/access/test ---------------------------------------

// accessTestRequest accepts either a partner UUID or a username; if both are
// given the username wins. Username is more convenient for CLI/UI; UUID is
// kept for internal callers that already have one.
type accessTestRequest struct {
	Caller         string `json:"caller,omitempty"`          // partner_id (UUID)
	CallerUsername string `json:"caller_username,omitempty"` // alternative; resolved to UUID
}

type decisionPathStep struct {
	Step    string `json:"step"`
	Matched bool   `json:"matched"`
	Detail  string `json:"detail"`
}

type accessTestResponse struct {
	AgentID        string             `json:"agent_id"`
	CallerID       string             `json:"caller_id"`
	CallerUsername string             `json:"caller_username"`
	Allowed        bool               `json:"allowed"`
	Level          string             `json:"level"`
	Reason         string             `json:"reason"`
	Path           []decisionPathStep `json:"path"`
}

// handleAccessTest returns an explained access decision — the same logic the
// gateway's hot path uses, but with the resolution-step breakdown attached
// so the Live test UI can render *why* a caller is or isn't allowed.
func (s *server) handleAccessTest(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	agentID := r.PathValue("id")
	if _, err := uuid.Parse(agentID); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid agent_id"})
		return
	}
	owner, wsID, err := s.agentMeta(r, cid, agentID)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return
	}
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	if !s.requirePermission(w, r, cid, caller, "workspace:read", "workspace", wsID) {
		return
	}
	var req accessTestRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	// Resolve caller: prefer caller_username (more useful for CLI/UI), fall
	// back to UUID for internal callers that already have one.
	if req.CallerUsername != "" {
		id, err := s.resolvePartnerByUsername(r.Context(), cid, req.CallerUsername)
		if err != nil {
			respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "caller username not found in this collective"})
			return
		}
		req.Caller = id
	}
	if req.Caller == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "caller or caller_username required"})
		return
	}
	if _, err := uuid.Parse(req.Caller); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "caller must be a UUID"})
		return
	}
	// Look up caller's username for the response (if not already known).
	var callerUsername string
	if req.CallerUsername != "" {
		callerUsername = req.CallerUsername
	} else {
		callerUsername, _ = s.acl.LookupUsername(r.Context(), cid, req.Caller)
	}

	rows, err := s.loadACLRows(r, cid, agentID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "acl load failed"})
		return
	}
	d := decideAccess(rows, req.Caller, owner)
	path := explainAccess(rows, req.Caller, owner)

	respondJSON(w, http.StatusOK, accessTestResponse{
		AgentID:        agentID,
		CallerID:       req.Caller,
		CallerUsername: strings.TrimSpace(callerUsername),
		Allowed:        d.Allowed,
		Level:          d.Level,
		Reason:         d.Reason,
		Path:           path,
	})
}
