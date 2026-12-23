// Keycloak user provisioning at invite-accept (ADR-0120). The gateway is the
// identity boundary, so creating the invited member's real Keycloak login lives
// here — via a realm-scoped service-account client (collective-provisioner) that
// holds ONLY realm-management:manage-users. No master-admin credential, no
// per-user attributes (collective_id is a hardcoded realm mapper; partner_id
// falls back to the sub). The created user's id IS the token's sub, which we use
// as the partners-row id so the two halves of the identity line up.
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

// kcClient talks to the Keycloak admin REST API as the provisioner service
// account. The secret is shared across an installation's realms; the realm is
// chosen per call (one realm == one collective).
type kcClient struct {
	base     string // e.g. http://localhost:8080
	clientID string // collective-provisioner
	secret   string // the service-account client secret
	http     *http.Client
}

func newKCClient(base, clientID, secret string) *kcClient {
	return &kcClient{
		base:     strings.TrimRight(base, "/"),
		clientID: clientID,
		secret:   secret,
		http:     &http.Client{Timeout: 10 * time.Second},
	}
}

// configured reports whether a provisioner secret is present — when absent the
// gateway cannot create Keycloak logins and the Partner/Associate accept path
// fails honestly rather than minting a dead-end account.
func (kc *kcClient) Configured() bool { return kc != nil && kc.secret != "" }

// token runs the client_credentials grant for the provisioner client in realm.
func (kc *kcClient) token(ctx context.Context, realm string) (string, error) {
	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {kc.clientID},
		"client_secret": {kc.secret},
	}
	u := kc.base + "/realms/" + url.PathEscape(realm) + "/protocol/openid-connect/token"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := kc.http.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("provisioner token %d", resp.StatusCode)
	}
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.AccessToken == "" {
		return "", fmt.Errorf("provisioner token: no access_token")
	}
	return out.AccessToken, nil
}

type kcCreateResult struct {
	UserID string // the Keycloak user id == the token's sub
	Status int    // upstream status (409 = username/email already exists)
}

// CreateUser creates an enabled, email-verified user with an immediate password
// (proven loginnable when email is present) and returns the new user's id (read
// from the Location header). A 409 is surfaced via Status so the caller can map
// it to "username or email already taken".
func (kc *kcClient) CreateUser(ctx context.Context, realm, username, email, firstName, lastName, password string) (kcCreateResult, error) {
	tok, err := kc.token(ctx, realm)
	if err != nil {
		return kcCreateResult{}, err
	}
	payload := map[string]any{
		"username":      username,
		"email":         email,
		"firstName":     firstName,
		"lastName":      lastName,
		"enabled":       true,
		"emailVerified": true,
		"credentials":   []map[string]any{{"type": "password", "value": password, "temporary": false}},
	}
	body, _ := json.Marshal(payload)
	u := kc.base + "/admin/realms/" + url.PathEscape(realm) + "/users"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return kcCreateResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := kc.http.Do(req)
	if err != nil {
		return kcCreateResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusConflict {
		return kcCreateResult{Status: http.StatusConflict}, fmt.Errorf("keycloak user conflict")
	}
	if resp.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(resp.Body)
		return kcCreateResult{Status: resp.StatusCode}, fmt.Errorf("keycloak create user %d: %s", resp.StatusCode, string(raw))
	}
	// Location: .../users/{id} — the id is the sub.
	id := ""
	if loc := resp.Header.Get("Location"); loc != "" {
		if i := strings.LastIndex(loc, "/"); i >= 0 {
			id = loc[i+1:]
		}
	}
	if id == "" {
		return kcCreateResult{Status: resp.StatusCode}, fmt.Errorf("keycloak create user: no id in Location")
	}
	return kcCreateResult{UserID: id, Status: resp.StatusCode}, nil
}

// DisableUser disables a Keycloak user, revoking all active sessions on next
// use. Used by the deactivate path (ADR-0142): the DB is stamped first, then
// KC is disabled — both sides are idempotent so a retry is safe.
func (kc *kcClient) DisableUser(ctx context.Context, realm, userID string) error {
	return kc.setEnabled(ctx, realm, userID, false)
}

// EnableUser re-enables a previously-disabled Keycloak user. Inverse of
// DisableUser; used by the reactivate path (ADR-0142).
func (kc *kcClient) EnableUser(ctx context.Context, realm, userID string) error {
	return kc.setEnabled(ctx, realm, userID, true)
}

// setEnabled is the shared body for DisableUser/EnableUser.
func (kc *kcClient) setEnabled(ctx context.Context, realm, userID string, enabled bool) error {
	tok, err := kc.token(ctx, realm)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]bool{"enabled": enabled})
	u := kc.base + "/admin/realms/" + url.PathEscape(realm) + "/users/" + url.PathEscape(userID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := kc.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNoContent {
		raw, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("keycloak set enabled=%v %d: %s", enabled, resp.StatusCode, string(raw))
	}
	return nil
}

// DeleteUser removes a user — the rollback when provisioning the platform rows
// fails after the Keycloak user was created (never leave a login the platform
// rejects).
func (kc *kcClient) DeleteUser(ctx context.Context, realm, userID string) error {
	tok, err := kc.token(ctx, realm)
	if err != nil {
		return err
	}
	u := kc.base + "/admin/realms/" + url.PathEscape(realm) + "/users/" + url.PathEscape(userID)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := kc.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("keycloak delete user %d", resp.StatusCode)
	}
	return nil
}

// splitName splits a display name into first/last for Keycloak's required
// profile fields. Names are sanitized first — Keycloak's person-name validator
// rejects punctuation like parentheses, so a display name of "New Partner
// (e2e)" would otherwise fail user creation. A single/blank token gets a stable
// placeholder surname (Keycloak requires lastName).
func splitName(display, fallback string) (first, last string) {
	display = sanitizeName(display)
	if display == "" {
		display = sanitizeName(fallback)
	}
	parts := strings.Fields(display)
	switch len(parts) {
	case 0:
		return "Member", "Member"
	case 1:
		return parts[0], "Member"
	default:
		return strings.Join(parts[:len(parts)-1], " "), parts[len(parts)-1]
	}
}

// sanitizeName keeps only characters Keycloak's default person-name validator
// accepts (letters, digits, space, hyphen, apostrophe, period) and collapses
// whitespace — so a free-form display name can't fail user creation.
func sanitizeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '\'' || r == '.':
			b.WriteRune(r)
		default:
			b.WriteRune(' ') // drop punctuation, keep word boundary
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}
