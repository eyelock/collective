// Partner Access Tokens (PATs) — ADR-0062.
//
// PATs are long-lived credentials that authenticate git smart HTTP clones of
// the workspace plugin bundle. The plaintext token is returned once on creation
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
		scope = "workspace:read"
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
