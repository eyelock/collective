// Invitation accept → member-session-token mint (FR72/FR58, ADR-0045).
//
// The gateway is the sole holder of the collective signing key (ADR-0032), so
// minting the invited member's standing credential must happen here. Acceptance
// is anonymous — the single-use invite token is the credential — and is gated
// by the registry: the gateway calls the registry's accept endpoint (which
// validates + consumes the token and creates the partner row + scope), and only
// then mints a member session token for the returned identity. There is no
// standalone "mint a token for any partner" endpoint — minting is always tied
// to a freshly-validated invitation.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/eyelock/collective/libs/httpx"
)

// memberAcceptResult mirrors the registry's acceptResult JSON. All invited
// members are associates now (ADR-0077); the edge is created from the card.
type memberAcceptResult struct {
	PartnerID      string `json:"partner_id"`
	Username       string `json:"username"`
	CollectiveID   string `json:"collective_id"`
	CollectiveSlug string `json:"collective_slug"`
	Tier           string `json:"tier"`
}

// inviteDescriptor is the registry's read-only peek (ADR-0120): tier + invitee
// email + collective slug, so the gateway can create the Keycloak user before
// the consuming accept.
type inviteDescriptor struct {
	Tier           string `json:"tier"`
	Email          string `json:"email"`
	CollectiveSlug string `json:"collective_slug"`
}

// inviteAcceptor consumes an invitation at the registry (creating the partner +
// scope). The gateway depends on this seam so handleAcceptInvitation can be
// unit-tested without a live registry.
type inviteAcceptor interface {
	// DescribeInvitation peeks the invitation without consuming it.
	DescribeInvitation(ctx context.Context, rawToken string) (*inviteDescriptor, int, error)
	// AcceptInvitation consumes the token and provisions rows with partnerID (the
	// Keycloak sub) as the partners-row id.
	AcceptInvitation(ctx context.Context, rawToken, partnerID, username, displayName string) (*memberAcceptResult, int, error)
}

// DescribeInvitation peeks the invitation at the registry (read-only).
func (rc *registryClient) DescribeInvitation(ctx context.Context, rawToken string) (*inviteDescriptor, int, error) {
	u := strings.TrimRight(rc.baseURL, "/") + "/v1/invitations/describe"
	body, _ := json.Marshal(map[string]string{"token": rawToken})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := rc.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, fmt.Errorf("registry describe %d: %s", resp.StatusCode, string(raw))
	}
	var d inviteDescriptor
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, resp.StatusCode, fmt.Errorf("decode describe result: %w", err)
	}
	return &d, resp.StatusCode, nil
}

// AcceptInvitation POSTs the raw token + the supplied partner id (the Keycloak
// sub) + invitee-supplied username/display name to the registry's consuming
// accept endpoint (ADR-0120). Returns the result, the registry HTTP status (so
// the gateway can mirror 400/404/409), and a transport error.
func (rc *registryClient) AcceptInvitation(ctx context.Context, rawToken, partnerID, username, displayName string) (*memberAcceptResult, int, error) {
	u := strings.TrimRight(rc.baseURL, "/") + "/v1/internal/invitations/accept"
	body, _ := json.Marshal(map[string]string{
		"token":        rawToken,
		"partner_id":   partnerID,
		"username":     username,
		"display_name": displayName,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := rc.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, fmt.Errorf("registry accept %d: %s", resp.StatusCode, string(raw))
	}
	var res memberAcceptResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, resp.StatusCode, fmt.Errorf("decode accept result: %w", err)
	}
	return &res, resp.StatusCode, nil
}

type acceptInviteRequest struct {
	Token       string `json:"token"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Password    string `json:"password"`
}

// handleAcceptInvitation consumes an invitation token and mints a member session token.
//
//	@Summary      Accept invitation
//	@Description  Anonymous endpoint. Validates the single-use invite token at the registry, creates the partner row, and returns a signed member session token.
//	@Tags         infrastructure
//	@Accept       json
//	@Produce      json
//	@Param        body  body      acceptInviteRequest  true  "Invite token + chosen username and display name"
//	@Success      200   {object}  map[string]interface{}
//	@Failure      400   {object}  map[string]string
//	@Failure      404   {object}  map[string]string
//	@Failure      409   {object}  map[string]string
//	@Router       /v1/invitations/accept [post]
func (s *server) handleAcceptInvitation(w http.ResponseWriter, r *http.Request) {
	if !s.kc.Configured() {
		s.logger.Error("invite accept attempted without a configured Keycloak provisioner")
		httpx.RespondJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "error", "reason": "account provisioning unavailable"})
		return
	}
	var req acceptInviteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Token) == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "token required"})
		return
	}
	token := strings.TrimSpace(req.Token)
	username := strings.TrimSpace(req.Username)
	display := strings.TrimSpace(req.DisplayName)
	password := req.Password
	if username == "" || len(password) < minActivationPassword {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "username and a password (min 8 chars) are required"})
		return
	}

	// 1) Peek the invitation (read-only) for the tier + admin-supplied email +
	// realm. Mirror the registry's client-error statuses.
	desc, status, err := s.invites.DescribeInvitation(r.Context(), token)
	if err != nil {
		switch status {
		case http.StatusNotFound, http.StatusConflict, http.StatusBadRequest:
			httpx.RespondJSON(w, status, map[string]string{"status": "error", "reason": "invitation not acceptable"})
		default:
			s.logger.Error("invite describe via registry failed", "err", err, "status", status)
			httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "accept failed"})
		}
		return
	}
	if strings.TrimSpace(desc.Email) == "" {
		s.logger.Error("invitation has no email — cannot create a login", "tier", desc.Tier)
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "error", "reason": "this invitation predates email capture — ask the admin to re-issue it"})
		return
	}

	// 2) Create the real Keycloak login in the collective's realm. The new user's
	// id IS the token sub, which becomes the partners-row id (ADR-0120).
	first, last := splitName(display, username)
	created, err := s.kc.CreateUser(r.Context(), desc.CollectiveSlug, username, desc.Email, first, last, password)
	if err != nil {
		if created.Status == http.StatusConflict {
			httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "error", "reason": "that username or email is already in use"})
			return
		}
		s.logger.Error("keycloak create user failed", "err", err)
		httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "account creation failed"})
		return
	}

	// 3) Consume the invite + provision the platform rows with partner_id = sub.
	res, status, err := s.invites.AcceptInvitation(r.Context(), token, created.UserID, username, display)
	if err != nil {
		// Roll back the Keycloak user — never leave a login the platform rejects.
		if delErr := s.kc.DeleteUser(r.Context(), desc.CollectiveSlug, created.UserID); delErr != nil {
			s.logger.Error("rollback of keycloak user failed after accept failure", "err", delErr, "user_id", created.UserID)
		}
		switch status {
		case http.StatusNotFound, http.StatusConflict, http.StatusBadRequest:
			httpx.RespondJSON(w, status, map[string]string{"status": "error", "reason": "invitation not acceptable"})
		default:
			s.logger.Error("invite accept via registry failed", "err", err, "status", status)
			httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "accept failed"})
		}
		return
	}

	// No member token: the invitee now has a real Keycloak login and signs in via
	// normal OIDC. The web sends them to /login.
	httpx.RespondJSON(w, http.StatusOK, map[string]any{
		"status":     "ok",
		"partner_id": res.PartnerID,
		"username":   res.Username,
		"collective": res.CollectiveSlug,
		"tier":       res.Tier,
	})
}

// minActivationPassword is the floor the gateway enforces before creating a
// Keycloak login (Keycloak's own policy is the authority above this).
const minActivationPassword = 8
