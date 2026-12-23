// Agent ownership-transfer nominations (ADR-0109, #235). The owner offers their
// own partner-owned agent up to the collective (agent:edit @ the agent's
// workspace — the same authority that edits it); a collective.admin approves or
// declines (agent:manage_collective @ collective). Approval re-scopes the agent
// to collective ownership in lock-step with the ADR-0094 CHECK. The same
// two-party shape as partner-membership nominations (FR63), about an agent.
package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/httpx"
)

type nominateAgentRequest struct {
	IsTemplate bool   `json:"is_template"`
	Rationale  string `json:"rationale"`
	// ConfirmExpose acknowledges that the agent is private — promoting it hands
	// it to the collective, a step toward exposure (#257). Required to nominate a
	// private agent so exposure is never a stray click; ignored for shared ones.
	ConfirmExpose bool `json:"confirm_expose"`
}

// POST /v1/agents/{id}/ownership-transfers — the owner offers their agent up.
func (s *server) handleNominateAgent(w http.ResponseWriter, r *http.Request) {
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
		respondJSON(w, http.StatusBadRequest, errBody("invalid agent_id"))
		return
	}
	agent, err := s.agentNominations.AgentForNomination(r.Context(), cid, agentID)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, errBody("agent not found"))
		return
	}
	if err != nil {
		s.logger.Error("agent-for-nomination lookup failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("lookup failed"))
		return
	}
	if ok, reason := canNominateAgent(agent.OwnerScope, agent.Withdrawn, agent.CollectiveNameTaken); !ok {
		respondJSON(w, http.StatusConflict, errBody(reason))
		return
	}
	// Owner gate: agent:edit on the agent's own workspace — only the partner who
	// can edit the agent may offer it up (#235: "it's their original agent").
	if !s.requirePermission(w, r, cid, caller, "agent:edit", "workspace", agent.WorkspaceID) {
		return
	}
	var req nominateAgentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		respondJSON(w, http.StatusBadRequest, errBody("invalid JSON"))
		return
	}
	rationale, err := cleanAgentNominationRationale(req.Rationale)
	if err != nil {
		respondJSON(w, http.StatusBadRequest, errBody(err.Error()))
		return
	}
	// Privacy guard (#257, ADR-0128): a private agent (no open/collective grant)
	// is owner-only. Promotion retains its ACLs verbatim and nulls the owner, so
	// it stays closed across the flip — but offering it up is the conscious first
	// step toward exposing it, so it must never be a stray click. Refuse unless
	// the owner explicitly confirms. Checked after the owner gate so the private
	// state never leaks to a non-owner.
	acls, err := s.acl.ListACLs(r.Context(), cid, agentID)
	if err != nil {
		s.logger.Error("acl lookup for nomination privacy guard failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("lookup failed"))
		return
	}
	if agentIsPrivate(acls) && !req.ConfirmExpose {
		respondJSON(w, http.StatusConflict, map[string]any{
			"status":           "error",
			"reason":           "this agent is private — no one but you can reach it (no open or collective access). Promoting it transfers ownership to the collective, the first step toward exposing it. Re-submit with confirm_expose to proceed knowingly.",
			"confirm_required": "confirm_expose",
		})
		return
	}
	id, err := s.agentNominations.CreateAgentNomination(r.Context(), cid, agentID, caller, req.IsTemplate, rationale)
	if err != nil {
		if strings.Contains(err.Error(), "uniq_agent_nominations_pending") {
			respondJSON(w, http.StatusConflict, errBody("this agent already has a pending nomination"))
			return
		}
		s.logger.Error("create agent nomination failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("nominate failed"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "nomination_id": id})
}

// GET /v1/agents/{id}/ownership-transfers — the owner's view of their agent's
// pending nomination (drives the Promote tab "under review" state, ADR-0109). Gated by
// agent:edit @ the agent's workspace — the same authority that may nominate it.
func (s *server) handleGetAgentNomination(w http.ResponseWriter, r *http.Request) {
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
		respondJSON(w, http.StatusBadRequest, errBody("invalid agent_id"))
		return
	}
	agent, err := s.agentNominations.AgentForNomination(r.Context(), cid, agentID)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, errBody("agent not found"))
		return
	}
	if err != nil {
		s.logger.Error("agent-for-nomination lookup failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("lookup failed"))
		return
	}
	if !s.requirePermission(w, r, cid, caller, "agent:edit", "workspace", agent.WorkspaceID) {
		return
	}
	nom, found, err := s.agentNominations.PendingNominationForAgent(r.Context(), cid, agentID)
	if err != nil {
		s.logger.Error("pending nomination lookup failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("query failed"))
		return
	}
	if !found {
		respondJSON(w, http.StatusOK, map[string]any{"nomination": nil})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"nomination": nom})
}

// GET /v1/ownership-transfers?status=pending — collective.admin review queue.
func (s *server) handleListAgentNominations(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	if !s.requirePermission(w, r, cid, caller, "agent:manage_collective", ScopeCollective, cid) {
		return
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	limit, offset := httpx.ParseLimitOffset(r)
	out, err := s.agentNominations.ListAgentNominations(r.Context(), cid, status, limit+1, offset)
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

type approveAgentNominationRequest struct {
	IsTemplate *bool `json:"is_template"` // optional admin override of the proposed kind
}

// POST /v1/ownership-transfers/{id}/approve
func (s *server) handleApproveAgentNomination(w http.ResponseWriter, r *http.Request) {
	cid, caller, nom, ok := s.requireAgentNomination(w, r)
	if !ok {
		return
	}
	if ok, reason := canResolveNomination(nom.Status); !ok {
		respondJSON(w, http.StatusConflict, errBody(reason))
		return
	}
	var req approveAgentNominationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		respondJSON(w, http.StatusBadRequest, errBody("invalid JSON"))
		return
	}
	name, err := s.agentNominations.Approve(r.Context(), cid, nom.ID, caller, req.IsTemplate)
	switch {
	case errors.Is(err, errAgentNotNominable):
		respondJSON(w, http.StatusConflict, errBody("the agent is no longer a partner-owned agent — nothing to promote"))
		return
	case errors.Is(err, errCollectiveNameTaken):
		respondJSON(w, http.StatusConflict, errBody("a collective agent of that name already exists"))
		return
	case err != nil:
		s.logger.Error("approve agent nomination failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("approve failed"))
		return
	}
	isTemplate := nom.IsTemplate
	if req.IsTemplate != nil {
		isTemplate = *req.IsTemplate
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"status": "ok", "agent_name": name, "owner_scope": "collective", "is_template": isTemplate,
	})
}

// POST /v1/ownership-transfers/{id}/decline
func (s *server) handleDeclineAgentNomination(w http.ResponseWriter, r *http.Request) {
	cid, caller, nom, ok := s.requireAgentNomination(w, r)
	if !ok {
		return
	}
	if ok, reason := canResolveNomination(nom.Status); !ok {
		respondJSON(w, http.StatusConflict, errBody(reason))
		return
	}
	if err := s.agentNominations.Decline(r.Context(), cid, nom.ID, caller); err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("decline failed"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// requireAgentNomination resolves collective + caller, requires
// agent:manage_collective at collective scope (the ADR-0094 authority over
// collective-owned agents), and loads the nomination scoped to the collective.
func (s *server) requireAgentNomination(w http.ResponseWriter, r *http.Request) (cid, caller string, nom agentNomination, ok bool) {
	cid = s.requireCollective(w, r)
	if cid == "" {
		return "", "", agentNomination{}, false
	}
	caller = s.requireCaller(w, r)
	if caller == "" {
		return "", "", agentNomination{}, false
	}
	if !s.requirePermission(w, r, cid, caller, "agent:manage_collective", ScopeCollective, cid) {
		return "", "", agentNomination{}, false
	}
	nom, err := s.agentNominations.AgentNominationByID(r.Context(), cid, r.PathValue("id"))
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, errBody("nomination not found"))
		return "", "", agentNomination{}, false
	}
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("lookup failed"))
		return "", "", agentNomination{}, false
	}
	return cid, caller, nom, true
}
