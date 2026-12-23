// Scoped invitations (FR72). A Partner (network:invite, owner-only) generates a
// single-use, expiring invite carrying tier + optional engagement scope +
// onboarding context. The raw token is returned once (to put in the magic
// link); only its hash is stored. Accepting is anonymous — the token is the
// credential — and mints the partner row + scope, returning an identity the
// gateway turns into a member session token (ADR-0045).
package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/httpx"
)

type createInviteRequest struct {
	CardID            string          `json:"card_id"`
	OnboardingContext json.RawMessage `json:"onboarding_context"`
	TTLHours          int             `json:"ttl_hours"`
}

// POST /v1/workspaces/{slug}/invitations — bring a card on board (ADR-0077).
// An invite is struck FROM a contractor card; acceptance mints the Associate.
func (s *server) handleCreateInvitation(w http.ResponseWriter, r *http.Request) {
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
	if !s.requirePermission(w, r, cid, caller, "network:invite", "workspace", wsID) {
		return
	}
	var req createInviteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, errBody("invalid JSON"))
		return
	}
	if err := validateBringOnBoard(req.CardID); err != nil {
		respondJSON(w, http.StatusBadRequest, errBody(err.Error()))
		return
	}
	// The card must exist, belong to this workspace's owner, and be active.
	cardID := strings.TrimSpace(req.CardID)
	c, err := s.cards.CardByID(r.Context(), cid, cardID)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, errBody("card not found"))
		return
	}
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("card lookup failed"))
		return
	}
	owner, err := s.network.WorkspaceOwner(r.Context(), wsID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("owner lookup failed"))
		return
	}
	if c.OwnerID != owner {
		respondJSON(w, http.StatusBadRequest, errBody("card not found in this workspace"))
		return
	}
	if ok, reason := canBringOnBoard(c.Status); !ok {
		respondJSON(w, http.StatusConflict, errBody(reason))
		return
	}
	// The card's contact becomes the Associate's login email (ADR-0120) — a real
	// Keycloak account is created at activation, which needs one. Require it here
	// so onboarding can't produce a login-less Associate.
	cardEmail := strings.TrimSpace(c.Contact)
	if !validInviteEmail(cardEmail) {
		respondJSON(w, http.StatusBadRequest, errBody("add a valid contact email to this card before bringing them on board"))
		return
	}
	raw, hash, err := generateInviteToken()
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("token generation failed"))
		return
	}
	ttl := defaultInviteTTL
	if req.TTLHours > 0 {
		ttl = time.Duration(req.TTLHours) * time.Hour
	}
	onboarding := ""
	if len(req.OnboardingContext) > 0 {
		onboarding = string(req.OnboardingContext)
	}
	id, err := s.invitations.CreateInvitation(r.Context(), cid, wsID, caller,
		cardID, cardEmail, onboarding, hash, time.Now().Add(ttl))
	if err != nil {
		s.logger.Error("create invitation failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("invite failed"))
		return
	}
	// The raw token is returned exactly once — the inviter puts it in the link.
	respondJSON(w, http.StatusOK, map[string]any{
		"status": "ok", "invitation_id": id, "token": raw,
	})
}

// GET /v1/workspaces/{slug}/invitations
func (s *server) handleListInvitations(w http.ResponseWriter, r *http.Request) {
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
	if !s.requirePermission(w, r, cid, caller, "network:invite", "workspace", wsID) {
		return
	}
	limit, offset := httpx.ParseLimitOffset(r)
	out, err := s.invitations.ListInvitations(r.Context(), cid, wsID, limit+1, offset)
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

// POST /v1/workspaces/{slug}/invitations/{id}/revoke
func (s *server) handleRevokeInvitation(w http.ResponseWriter, r *http.Request) {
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
	if !s.requirePermission(w, r, cid, caller, "network:invite", "workspace", wsID) {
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

// POST /v1/invitations/describe — ANONYMOUS peek (the token is the credential),
// read-only (does NOT consume). The gateway calls this to read the invitee email
// + tier + collective slug so it can create the Keycloak user before the
// consuming accept (ADR-0120).
func (s *server) handleDescribeInvitation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Token) == "" {
		respondJSON(w, http.StatusBadRequest, errBody("token required"))
		return
	}
	d, err := s.invitations.DescribeInvitation(r.Context(), hashInviteToken(req.Token), time.Now())
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		respondJSON(w, http.StatusNotFound, errBody("invalid or unknown invitation"))
		return
	case errors.Is(err, errInviteNotAcceptable):
		respondJSON(w, http.StatusConflict, errBody("invitation has already been used, revoked, or expired"))
		return
	case err != nil:
		respondJSON(w, http.StatusInternalServerError, errBody("describe failed"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"tier": d.Tier, "email": d.Email, "collective_slug": d.CollectiveSlug,
	})
}

type acceptInviteRequest struct {
	Token       string `json:"token"`
	PartnerID   string `json:"partner_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

// POST /v1/invitations/accept — the gateway calls this AFTER creating the
// Keycloak user (ADR-0120). It supplies that user's id as partner_id so the
// partners row PK == the Keycloak sub (no partner_id attribute needed). The
// token is the authority — this consumes it and provisions the tier's rows.
func (s *server) handleAcceptInvitation(w http.ResponseWriter, r *http.Request) {
	var req acceptInviteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Token) == "" {
		respondJSON(w, http.StatusBadRequest, errBody("token required"))
		return
	}
	partnerID := strings.TrimSpace(req.PartnerID)
	if partnerID == "" {
		respondJSON(w, http.StatusBadRequest, errBody("partner_id required"))
		return
	}
	username := strings.TrimSpace(req.Username)
	if err := validateInviteeUsername(username); err != nil {
		respondJSON(w, http.StatusBadRequest, errBody(err.Error()))
		return
	}
	displayName := strings.TrimSpace(req.DisplayName)
	if displayName == "" {
		displayName = username
	}
	res, err := s.invitations.AcceptInvitation(r.Context(), hashInviteToken(req.Token), partnerID, username, displayName, time.Now())
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		respondJSON(w, http.StatusNotFound, errBody("invalid or unknown invitation"))
		return
	case errors.Is(err, errInviteNotAcceptable):
		respondJSON(w, http.StatusConflict, errBody("invitation has already been used, revoked, or expired"))
		return
	case errors.Is(err, errInviteUsernameTaken):
		respondJSON(w, http.StatusConflict, errBody("the invited username is already taken"))
		return
	case err != nil:
		s.logger.Error("accept invitation failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("accept failed"))
		return
	}
	respondJSON(w, http.StatusOK, res)
}
