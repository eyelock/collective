package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// platformClient drives the registry the way the web app does: it forwards the
// inviting owner's Keycloak JWT as a bearer token, and the registry takes caller
// + collective from the token (no ?caller= bare-trust remains). This is what
// makes invite mode the PRODUCT path rather than a bypass.
type platformClient struct {
	registryURL string
	ownerToken  string // the inviting Partner's Keycloak access token (never logged)
	http        *http.Client
}

func newPlatformClient(registryURL, ownerToken string) *platformClient {
	return &platformClient{
		registryURL: strings.TrimRight(registryURL, "/"),
		ownerToken:  ownerToken,
		http:        &http.Client{Timeout: 30 * time.Second},
	}
}

// cardSummary is the subset of a contractor card we read back.
type cardSummary struct {
	ID     string `json:"card_id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

// invitationSummary mirrors the registry's invitationView for verify-after.
type invitationSummary struct {
	ID        string `json:"invitation_id"`
	Tier      string `json:"tier"`
	CardID    string `json:"card_id"`
	Status    string `json:"status"`
	ExpiresAt string `json:"expires_at"`
}

// CreateCard adds a contractor card to the owner's rolodex and returns its id.
// A card is the thing an invitation is struck from (ADR-0077).
func (p *platformClient) CreateCard(ctx context.Context, ownerSlug, name, contact string, skills []string) (string, error) {
	body, _ := json.Marshal(map[string]any{
		"name":    name,
		"contact": contact,
		"skills":  skills,
	})
	var out struct {
		CardID string `json:"card_id"`
	}
	if err := p.do(ctx, http.MethodPost, "/v1/workspaces/"+url.PathEscape(ownerSlug)+"/cards", body, &out); err != nil {
		return "", err
	}
	return out.CardID, nil
}

// ListCards returns the owner's rolodex — used to find an existing card by name
// (idempotency) before creating a duplicate.
func (p *platformClient) ListCards(ctx context.Context, ownerSlug string) ([]cardSummary, error) {
	var out struct {
		Cards []cardSummary `json:"cards"`
	}
	if err := p.do(ctx, http.MethodGet, "/v1/workspaces/"+url.PathEscape(ownerSlug)+"/cards", nil, &out); err != nil {
		return nil, err
	}
	return out.Cards, nil
}

// CreateInvitation strikes an invite FROM a card (ADR-0077) and returns the raw
// single-use token (shown exactly once).
func (p *platformClient) CreateInvitation(ctx context.Context, ownerSlug, cardID string, ttlHours int) (string, string, error) {
	payload := map[string]any{"card_id": cardID}
	if ttlHours > 0 {
		payload["ttl_hours"] = ttlHours
	}
	body, _ := json.Marshal(payload)
	var out struct {
		InvitationID string `json:"invitation_id"`
		Token        string `json:"token"`
	}
	if err := p.do(ctx, http.MethodPost, "/v1/workspaces/"+url.PathEscape(ownerSlug)+"/invitations", body, &out); err != nil {
		return "", "", err
	}
	return out.InvitationID, out.Token, nil
}

// ListInvitations returns the owner's invitations — the verify-after read for
// invite mode (we GET the invitation back and confirm it is pending).
func (p *platformClient) ListInvitations(ctx context.Context, ownerSlug string) ([]invitationSummary, error) {
	var out struct {
		Invitations []invitationSummary `json:"invitations"`
	}
	if err := p.do(ctx, http.MethodGet, "/v1/workspaces/"+url.PathEscape(ownerSlug)+"/invitations", nil, &out); err != nil {
		return nil, err
	}
	return out.Invitations, nil
}

// do performs an authenticated registry call and decodes the JSON result into
// out (nil to ignore the body). A non-2xx is returned as an error carrying the
// registry's reason — never the bearer token.
func (p *platformClient) do(ctx context.Context, method, path string, body []byte, out any) error {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.registryURL+path, r)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.ownerToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	rb, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s returned %d: %s", method, path, resp.StatusCode, registryReason(rb))
	}
	if out != nil && len(rb) > 0 {
		if err := json.Unmarshal(rb, out); err != nil {
			return fmt.Errorf("decode %s response: %w", path, err)
		}
	}
	return nil
}

// registryReason pulls the registry's {"reason": ...} out of an error body.
func registryReason(body []byte) string {
	var e struct {
		Reason string `json:"reason"`
		Error  string `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil {
		if e.Reason != "" {
			return e.Reason
		}
		if e.Error != "" {
			return e.Error
		}
	}
	s := strings.TrimSpace(string(body))
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}
