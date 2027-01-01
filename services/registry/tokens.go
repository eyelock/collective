// Partner Access Tokens (PATs) — ADR-0062.
//
// A PAT has one scope. The workspace scopes authenticate git smart HTTP clones
// of the workspace plugin bundle; evals:run opens only the gateway's eval run
// routes (ADR-0198). Each is refused where the other is asked for. The plaintext token is returned once on creation
// and never stored; only its sha256 hash lives in partner_tokens.
//
// Routes:
//
//	POST   /v1/workspaces/{slug}/tokens
//	GET    /v1/workspaces/{slug}/tokens
//	DELETE /v1/workspaces/{slug}/tokens/{id}
package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"time"
)

const tokenPrefix = "cpt_"

// The scopes a new token may have.
const (
	scopeWorkspaceRead  = "workspace:read"
	scopeWorkspaceWrite = "workspace:write"
	scopeEvalsRun       = "evals:run"
)

// evalsTokenMaxLife is how far ahead an evals:run token may end.
const evalsTokenMaxLife = 90 * 24 * time.Hour

// POST /v1/workspaces/{slug}/tokens
func (s *server) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	slug := r.PathValue("slug")
	wsID, err := s.workspaces.ResolveWorkspace(r.Context(), cid, slug)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "workspace not found"})
		return
	}
	if ok := s.requirePermission(w, r, cid, caller, "token:write", "workspace", wsID); !ok {
		return
	}

	var req struct {
		Name      string  `json:"name"`
		Scope     string  `json:"scope"`
		ExpiresAt *string `json:"expires_at,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	if req.Name == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "name is required"})
		return
	}
	scope := req.Scope
	if scope == "" {
		scope = scopeWorkspaceRead
	}
	switch scope {
	case scopeWorkspaceRead, scopeWorkspaceWrite, scopeEvalsRun:
	default:
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "unknown scope: use workspace:read, workspace:write or evals:run"})
		return
	}

	var expiresAt *time.Time
	if req.ExpiresAt != nil {
		t, err := time.Parse(time.RFC3339, *req.ExpiresAt)
		if err != nil {
			respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "expires_at must be RFC3339"})
			return
		}
		expiresAt = &t
	}
	if scope == scopeEvalsRun {
		now := time.Now()
		if expiresAt == nil || !expiresAt.After(now) || expiresAt.After(now.Add(evalsTokenMaxLife)) {
			respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "an evals:run token needs expires_at, in the future and at most 90 days ahead"})
			return
		}
	}

	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		s.logger.Error("token rand read failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "token generation failed"})
		return
	}
	plaintext := tokenPrefix + hex.EncodeToString(raw)
	sum := sha256.Sum256([]byte(plaintext))
	tokenHash := hex.EncodeToString(sum[:])

	row, err := s.tokens.CreateToken(r.Context(), caller, req.Name, scope, tokenHash, expiresAt)
	if err != nil {
		s.logger.Error("create token failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "store failed"})
		return
	}

	respondJSON(w, http.StatusCreated, map[string]any{
		"token": plaintext, // shown once — not retrievable again
		"id":    row.ID,
		"name":  row.Name,
		"scope": row.Scope,
	})
}

// GET /v1/workspaces/{slug}/tokens
func (s *server) handleListTokens(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	slug := r.PathValue("slug")
	wsID, err := s.workspaces.ResolveWorkspace(r.Context(), cid, slug)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "workspace not found"})
		return
	}
	if ok := s.requirePermission(w, r, cid, caller, "token:write", "workspace", wsID); !ok {
		return
	}

	rows, err := s.tokens.ListTokens(r.Context(), caller)
	if err != nil {
		s.logger.Error("list tokens failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	if rows == nil {
		rows = []TokenRow{}
	}
	respondJSON(w, http.StatusOK, map[string]any{"tokens": rows})
}

// DELETE /v1/workspaces/{slug}/tokens/{id}
func (s *server) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	slug := r.PathValue("slug")
	wsID, err := s.workspaces.ResolveWorkspace(r.Context(), cid, slug)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "workspace not found"})
		return
	}
	if ok := s.requirePermission(w, r, cid, caller, "token:write", "workspace", wsID); !ok {
		return
	}

	tokenID := r.PathValue("id")
	n, err := s.tokens.RevokeToken(r.Context(), tokenID, caller)
	if err != nil {
		s.logger.Error("revoke token failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "store failed"})
		return
	}
	if n == 0 {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "token not found"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
