// Agent ACL management — GET/PUT /v1/agents/{id}/acls.
//
// The PUT path is the only registry-side mutation of an agent's ACL set in
// the Phase 2 platform. It runs in a single transaction:
//  1. DELETE all current rows for the agent
//  2. INSERT every row from the request body
//  3. INSERT an acl.changed outbox event with the agent id + collective id
//
// The gateway's ACL cache (Phase 1 — none; gateway calls registry every
// interact) is not yet outbox-driven. The acl.changed event is emitted so
// future cache layers (and external consumers like the notifier or an audit
// pipeline) have a single source of truth without polling.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// maxACLEntriesPerAgent is the write-path cardinality cap (#394 "right fix").
// listTruncationLimit (acl_store.go) stays as a defensive read-time safety
// net — this is the primary guard: it prevents the set from ever reaching a
// size where the read-side LIMIT could silently truncate what requireACL
// evaluates. Not yet configurable per plan tier (#394 floated that); a single
// fixed limit is the simplest thing that closes the correctness bug today.
const maxACLEntriesPerAgent = 200

type aclRow struct {
	Subject string `json:"subject"`
	Level   string `json:"level"`
}

type putACLsRequest struct {
	ACLs   []aclRow `json:"acls"`
	Reason string   `json:"reason,omitempty"` // optional audit note (C2 prep)
}

// GET /v1/agents/{id}/acls?collective_id=<slug>&caller=<uuid>
// Requires agent:acl_edit on the agent's workspace.
func (s *server) handleListAgentACLs(w http.ResponseWriter, r *http.Request) {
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
	// Scope-aware gate (ADR-0094): partner agents → agent:acl_edit on their
	// workspace; collective agents → agent:manage_collective at collective scope.
	if !s.requireAgentManage(w, r, cid, caller, "agent:acl_edit", agentID) {
		return
	}
	out, err := s.acl.ListACLs(r.Context(), cid, agentID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"agent_id": agentID, "acls": out})
}

// PUT /v1/agents/{id}/acls?collective_id=<slug>&caller=<uuid>
// Replaces the ACL set atomically + emits acl.changed for cache invalidation.
func (s *server) handlePutAgentACLs(w http.ResponseWriter, r *http.Request) {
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
	// Scope-aware gate (ADR-0094): partner agents → agent:acl_edit on their
	// workspace; collective agents → agent:manage_collective at collective scope.
	if !s.requireAgentManage(w, r, cid, caller, "agent:acl_edit", agentID) {
		return
	}
	var req putACLsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	// #394: reject at the write path instead of letting the set grow past the
	// LIMIT 500 read-time cap, where resolveAccess/ListACLs would silently
	// evaluate a truncated view of the real ACL set — a security correctness
	// bug, not just a UX one. 422 (not 400): the request is well-formed, it's
	// the resulting state that's unacceptable.
	if len(req.ACLs) > maxACLEntriesPerAgent {
		respondJSON(w, http.StatusUnprocessableEntity, map[string]string{
			"status": "error",
			"reason": fmt.Sprintf("too many ACL entries: %d exceeds the %d-entry limit per agent", len(req.ACLs), maxACLEntriesPerAgent),
		})
		return
	}
	// Validate each row: subject must be "open" or "partner:<uuid>" or
	// "collective"; level must be one of the CHECK-constraint values.
	for _, row := range req.ACLs {
		if !validACLSubject(row.Subject) {
			respondJSON(w, http.StatusBadRequest, map[string]string{
				"status": "error",
				"reason": "subject must be 'open', 'collective', or 'partner:<uuid>': " + row.Subject,
			})
			return
		}
		if row.Level != "full" && row.Level != "bounded" && row.Level != "denied" {
			respondJSON(w, http.StatusBadRequest, map[string]string{
				"status": "error",
				"reason": "level must be 'full', 'bounded', or 'denied': " + row.Level,
			})
			return
		}
	}

	// Snapshot the current ACL set so the store can write a before_snapshot row
	// to acl_changes in the same transaction. The snapshot is the ground truth
	// for audit (and "undo" if we ever build it).
	before, err := s.acl.ListACLs(r.Context(), cid, agentID)
	if err != nil {
		s.logger.Error("acl snapshot failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "snapshot failed"})
		return
	}

	// Replace + audit + outbox emit, atomically (ADR-0019).
	if err := s.acl.ReplaceACLs(r.Context(), cid, agentID, caller, req.ACLs, before, req.Reason); err != nil {
		s.logger.Error("acl replace failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "acl update failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "agent_id": agentID, "count": len(req.ACLs)})
}

// requireAgentManage enforces the right gate for mutating an agent, by its
// ownership scope (ADR-0094). A partner-owned agent uses the caller-supplied
// workspace-scoped permission (agent:edit / agent:delete) on the agent's own
// workspace; a collective-owned agent (NULL workspace) uses the registry-checked
// agent:manage_collective at collective scope (the ADR-0088/0091 pattern). On a
// missing agent it writes 404; on denial it writes 403; returns false in both.
func (s *server) requireAgentManage(w http.ResponseWriter, r *http.Request, cid, caller, partnerPerm, agentID string) bool {
	scope, wsID, err := s.workspaces.AgentScope(r.Context(), cid, agentID)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return false
	}
	if err != nil {
		s.logger.Error("agent scope lookup failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return false
	}
	if scope == "collective" {
		return s.requirePermission(w, r, cid, caller, "agent:manage_collective", ScopeCollective, cid)
	}
	return s.requirePermission(w, r, cid, caller, partnerPerm, "workspace", wsID)
}

// requireWorkspaceSkillManage enforces the right gate for a skill (or other
// workspace-level) write, by the WORKSPACE's owner scope (ADR-0134). A partner
// workspace uses the caller-supplied workspace-scoped permission (e.g.
// skill:write) on that workspace; the collective workspace uses the
// registry-checked agent:manage_collective at collective scope (the
// ADR-0088/0091 pattern). Mirrors requireAgentManage, but keyed off the
// workspace marker rather than the agent's owner_scope — collective fixtures'
// skills live in the collective workspace and only admins edit them, while
// members still invoke the agents through each agent's own ACL. On a missing
// workspace it writes 404; on denial 403; returns false in both.
func (s *server) requireWorkspaceSkillManage(w http.ResponseWriter, r *http.Request, cid, caller, partnerPerm, workspaceID string) bool {
	scope, err := s.workspaces.WorkspaceOwnerScope(r.Context(), cid, workspaceID)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "workspace not found"})
		return false
	}
	if err != nil {
		s.logger.Error("workspace scope lookup failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return false
	}
	if scope == "collective" {
		return s.requirePermission(w, r, cid, caller, "agent:manage_collective", ScopeCollective, cid)
	}
	return s.requirePermission(w, r, cid, caller, partnerPerm, "workspace", workspaceID)
}

// validACLSubject is the same check used by the gateway when interpreting
// ACL rows during resolution. Keeping it in lock-step here avoids the PUT
// accepting a row the gateway would silently ignore.
func validACLSubject(s string) bool {
	if s == "open" || s == "collective" {
		return true
	}
	const prefix = "partner:"
	if len(s) <= len(prefix) {
		return false
	}
	if s[:len(prefix)] != prefix {
		return false
	}
	_, err := uuid.Parse(s[len(prefix):])
	return err == nil
}
