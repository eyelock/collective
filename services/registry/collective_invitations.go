// Collective-direct Partner invites (ADR-0120). The collective on-ramp: a
// collective admin invites a full Partner directly. Card-less, workspace-less at
// invite time (the act is collective-level, not personal), so it creates no
// introducer edge — acceptance provisions the new Partner's own workspace
// (invitations_store.go AcceptInvitation, tier='partner' branch).
//
//	POST   /v1/admin/invitations          — create a Partner invite (token once)
//	GET    /v1/admin/invitations          — list this collective's Partner invites
//	POST   /v1/admin/invitations/{id}/revoke
//
// All gated by collective:admin at collective scope (adminGate, ADR-0088) — NOT
// network:invite (that gate is for the personal workspace lane).
package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/eyelock/collective/libs/httpx"
)

type createCollectiveInviteRequest struct {
	Email    string `json:"email"`
	TTLHours int    `json:"ttl_hours"`
}

// POST /v1/admin/invitations
func (s *server) handleCreateCollectiveInvitation(w http.ResponseWriter, r *http.Request) {
	cid := s.adminGate(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	var req createCollectiveInviteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, errBody("invalid JSON"))
		return
	}
	// Email is required (ADR-0120): acceptance creates a real Keycloak login,
	// which needs an email — the admin supplies it at invite time.
	email := strings.TrimSpace(req.Email)
	if !validInviteEmail(email) {
		respondJSON(w, http.StatusBadRequest, errBody("a valid invitee email is required"))
		return
	}
	raw, hash, err := generateInviteToken()
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("token generation failed"))
		return
	}
	ttl := defaultInviteTTL
	if hours, err := s.partnerDB.GetPartnerInviteTTLHours(r.Context(), cid); err == nil && hours > 0 {
		ttl = time.Duration(hours) * time.Hour
	}
	if req.TTLHours > 0 {
		ttl = time.Duration(req.TTLHours) * time.Hour
	}
	id, err := s.invitations.CreateCollectiveInvitation(r.Context(), cid, caller, email, hash, time.Now().Add(ttl))
	if err != nil {
		s.logger.Error("create collective invitation failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("invite failed"))
		return
	}
	// The raw token is returned exactly once — the admin puts it in the link.
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "invitation_id": id, "token": raw})
}

// GET /v1/admin/invitations
func (s *server) handleListCollectiveInvitations(w http.ResponseWriter, r *http.Request) {
	cid := s.adminGate(w, r)
	if cid == "" {
		return
	}
	limit, offset := httpx.ParseLimitOffset(r)
	out, err := s.invitations.ListCollectiveInvitations(r.Context(), cid, limit+1, offset)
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

// POST /v1/admin/invitations/{id}/revoke
func (s *server) handleRevokeCollectiveInvitation(w http.ResponseWriter, r *http.Request) {
	cid := s.adminGate(w, r)
	if cid == "" {
		return
	}
	n, err := s.invitations.RevokeInvitation(r.Context(), cid, r.PathValue("id"))
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("revoke failed"))
		return
	}
	if n == 0 {
		respondJSON(w, http.StatusConflict, errBody("no pending invitation to revoke"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
