// Agent drafts — Wave 2 C4.
//
// Wizard scratchpads for the web's agent builder. Persisted in Postgres
// so a Partner can resume across browser sessions. The draft JSONB holds
// per-step inputs; on final save we run an atomic transaction that
// creates the agent + acl rows + acl_changes audit row + deletes the
// draft.
//
// Drafts are partner-private — only the creating partner can read/update/
// save/discard a draft. Co-admins on the workspace cannot pick them up.
package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/eyelock/collective/libs/httpx"
)

type Draft struct {
	ID           string          `json:"draft_id"`
	CollectiveID string          `json:"collective_id"`
	WorkspaceID  string          `json:"workspace_id"`
	PartnerID    string          `json:"partner_id"`
	Draft        json.RawMessage `json:"draft"`
	CurrentStep  int             `json:"current_step"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

// POST /v1/workspaces/{slug}/agent-drafts?collective_id=<slug>&caller=<uuid>
// Creates an empty draft. Returns { draft_id, current_step: 1 }.
func (s *server) handleCreateDraft(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	slug := r.PathValue("slug")
	wsID := s.resolveWorkspaceOrNotFound(w, r, cid, slug)
	if wsID == "" {
		return
	}
	if !s.requirePermission(w, r, cid, caller, "agent:create", "workspace", wsID) {
		return
	}

	draftID, err := s.drafts.CreateDraft(r.Context(), cid, wsID, caller)
	if err != nil {
		s.logger.Error("create draft failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "insert failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "draft_id": draftID, "current_step": 1})
}

// GET /v1/workspaces/{slug}/agent-drafts?collective_id=<slug>&caller=<uuid>
// Lists the caller's drafts in this workspace (most recent first).
func (s *server) handleListDrafts(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	slug := r.PathValue("slug")
	wsID := s.resolveWorkspaceOrNotFound(w, r, cid, slug)
	if wsID == "" {
		return
	}

	limit, offset := httpx.ParseLimitOffset(r)
	out, err := s.drafts.ListDrafts(r.Context(), cid, wsID, caller, limit+1, offset)
	if err != nil {
		s.logger.Error("list drafts failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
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

// GET /v1/agent-drafts/{id}?collective_id=<slug>&caller=<uuid>
// Fetch a specific draft. Partner-private — silent 404 to non-owners (no
// existence leak).
func (s *server) handleGetDraft(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	id := r.PathValue("id")

	d, err := s.loadDraftForOwner(r, cid, id, caller)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "draft not found"})
		return
	}
	respondJSON(w, http.StatusOK, d)
}

// PATCH /v1/agent-drafts/{id}?collective_id=<slug>&caller=<uuid>
// Body: { "draft": <jsonb>, "current_step": <int> }
// Merges `draft` into the existing draft JSONB (top-level keys overwritten,
// jsonb_set semantics) and optionally advances current_step. Partner-private.
func (s *server) handlePatchDraft(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	id := r.PathValue("id")

	if _, err := s.loadDraftForOwner(r, cid, id, caller); err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "draft not found"})
		return
	}

	var req struct {
		Draft       json.RawMessage `json:"draft"`
		CurrentStep *int            `json:"current_step,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	if len(req.Draft) == 0 {
		req.Draft = []byte(`{}`)
	}

	step := 0
	if req.CurrentStep != nil {
		step = *req.CurrentStep
	}

	if err := s.drafts.PatchDraft(r.Context(), string(req.Draft), step, id, cid, caller); err != nil {
		s.logger.Error("patch draft failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// DELETE /v1/agent-drafts/{id}?collective_id=<slug>&caller=<uuid>
// Discard a draft. Partner-private.
func (s *server) handleDeleteDraft(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	id := r.PathValue("id")

	affected, err := s.drafts.DeleteDraft(r.Context(), id, cid, caller)
	if err != nil {
		s.logger.Error("delete draft failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "delete failed"})
		return
	}
	if affected == 0 {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "draft not found"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// POST /v1/agent-drafts/{id}/save?collective_id=<slug>&caller=<uuid>
// Atomic save: insert agent + acl rows + acl_changes audit row + delete the
// draft. Either all or none. Returns { agent_id } on success.
//
// Reads the draft JSONB and expects this shape (validated):
//
//	{
//	  "name": "tell-me-a-poem",
//	  "description": "Returns a short poem on request",
//	  "engagement_levels": ["assistant","probe"],
//	  "system_prompt": "...",
//	  "response_field": "poem",
//	  "acls": [ {"subject":"open","level":"probe"}, ... ]
//	}
func (s *server) handleSaveDraft(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	id := r.PathValue("id")

	d, err := s.loadDraftForOwner(r, cid, id, caller)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "draft not found"})
		return
	}

	var body struct {
		Name             string     `json:"name"`
		Description      string     `json:"description"`
		EngagementLevels []string   `json:"engagement_levels"`
		SystemPrompt     string     `json:"system_prompt"`
		ResponseField    string     `json:"response_field"`
		Acls             []draftACL `json:"acls"`
		// FR15 / FR66 / ADR-0119 — optional fields
		RiskLevel       string `json:"risk_level"`
		PreferredModel  string `json:"preferred_model"`
		PreferredVendor string `json:"preferred_vendor"`
	}
	if err := json.Unmarshal(d.Draft, &body); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "draft jsonb does not parse"})
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	if body.Name == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "name required"})
		return
	}
	if body.ResponseField == "" {
		body.ResponseField = "answer"
	}

	// Permission re-check (the partner might have lost agent:create since
	// they started the wizard).
	if !s.requirePermission(w, r, cid, caller, "agent:create", "workspace", d.WorkspaceID) {
		return
	}

	agentID, err := s.drafts.SaveDraft(r.Context(), cid, d.WorkspaceID, caller, id, body.Name, body.Description, body.SystemPrompt, body.ResponseField, body.RiskLevel, body.PreferredModel, body.PreferredVendor, body.Acls)
	if err != nil {
		if strings.Contains(err.Error(), "duplicate") || strings.Contains(err.Error(), "agents_collective_owner_name") {
			respondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": "agent name already in use for this owner"})
			return
		}
		s.logger.Error("save draft failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "save failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok", "agent_id": agentID})
}

// loadDraftForOwner returns the draft if and only if it exists and belongs
// to the caller within the given collective. Returns an error otherwise —
// the caller should respond 404 (no existence leak).
func (s *server) loadDraftForOwner(r *http.Request, cid, draftID, caller string) (*Draft, error) {
	return s.drafts.LoadDraftForOwner(r.Context(), cid, draftID, caller)
}
