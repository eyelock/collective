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

// keycloakClient talks to the Keycloak admin REST API (direct mode only). It
// holds an admin access token obtained via the master realm's password grant.
// No secret is ever logged — the token and password stay inside the client.
type keycloakClient struct {
	base   string // e.g. http://localhost:8080
	realm  string // the collective realm we provision into
	client string // public client whose mappers carry the attributes
	http   *http.Client
	token  string // admin access token (bearer)
}

// kcUser is the admin-API representation we create. lastName is REQUIRED —
// omitting it was one of the six manual failures (Keycloak's user profile
// rejects attribute writes when a required field is unset).
type kcUser struct {
	Username      string              `json:"username"`
	Email         string              `json:"email,omitempty"`
	FirstName     string              `json:"firstName"`
	LastName      string              `json:"lastName"`
	Enabled       bool                `json:"enabled"`
	EmailVerified bool                `json:"emailVerified"`
	Attributes    map[string][]string `json:"attributes,omitempty"`
	Credentials   []kcCredential      `json:"credentials,omitempty"`
}

type kcCredential struct {
	Type      string `json:"type"`
	Value     string `json:"value"`
	Temporary bool   `json:"temporary"`
}

// newKeycloakClient obtains an admin token via the master realm direct grant.
// Fails closed with a clear message if Keycloak is unreachable or the creds are
// wrong — the rest of direct mode depends on this token.
func newKeycloakClient(ctx context.Context, cfg config) (*keycloakClient, error) {
	kc := &keycloakClient{
		base:   strings.TrimRight(cfg.keycloakBase, "/"),
		realm:  cfg.realm,
		client: cfg.clientID,
		http:   &http.Client{Timeout: 30 * time.Second},
	}
	tok, err := kc.adminToken(ctx, cfg.adminUser, cfg.adminPass)
	if err != nil {
		return nil, fmt.Errorf("authenticate to Keycloak admin at %s: %w", kc.base, err)
	}
	kc.token = tok
	return kc, nil
}

// adminToken runs the master-realm password grant for the admin-cli client.
func (kc *keycloakClient) adminToken(ctx context.Context, user, pass string) (string, error) {
	form := url.Values{
		"grant_type": {"password"},
		"client_id":  {"admin-cli"},
		"username":   {user},
		"password":   {pass},
	}
	tokenURL := kc.base + "/realms/master/protocol/openid-connect/token"
	return kc.passwordGrant(ctx, tokenURL, form)
}

// MintUserToken runs the password grant for the COLLECTIVE realm's public client
// as the provisioned user — the verify-after step that proves the attribute
// mappers fired. directAccessGrantsEnabled is true on collective-platform.
func (kc *keycloakClient) MintUserToken(ctx context.Context, username, password string) (string, error) {
	form := url.Values{
		"grant_type": {"password"},
		"client_id":  {kc.client},
		"username":   {username},
		"password":   {password},
	}
	tokenURL := kc.base + "/realms/" + url.PathEscape(kc.realm) + "/protocol/openid-connect/token"
	return kc.passwordGrant(ctx, tokenURL, form)
}

// passwordGrant POSTs an OIDC password grant and returns the access token.
func (kc *keycloakClient) passwordGrant(ctx context.Context, tokenURL string, form url.Values) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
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
		// The body can echo the password grant's error; surface only the status
		// and Keycloak's error code, never the request form.
		return "", fmt.Errorf("token endpoint returned %d: %s", resp.StatusCode, errorDescription(body))
	}
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("decode token response: %w", err)
	}
	if out.AccessToken == "" {
		return "", fmt.Errorf("token endpoint returned no access_token")
	}
	return out.AccessToken, nil
}

// unmanagedPolicy is the only unmanagedAttributePolicy a collective realm may
// have. partner_id, partner_role and collective_id identify the caller to the
// platform, so an administrator writes them and the member cannot.
const unmanagedPolicy = "ADMIN_EDIT"

// EnableUnmanagedAttributes sets unmanagedAttributePolicy=ADMIN_EDIT on the
// realm's USER PROFILE config (Keycloak 24 keeps it under /users/profile, NOT on
// the realm representation), whatever it was before. With the policy unset,
// custom attributes written via the admin API are silently dropped. We GET the
// current profile and PUT it back with the field merged in, so the existing
// attribute/group definitions are preserved. Idempotent: a no-op if already set.
// Returns whether a change was applied (for honest logging).
//
// Changing the policy does not change attribute values already stored; the
// check-identities mode compares those with the database.
func (kc *keycloakClient) EnableUnmanagedAttributes(ctx context.Context) (changed bool, err error) {
	profileURL := kc.base + "/admin/realms/" + url.PathEscape(kc.realm) + "/users/profile"
	cur, err := kc.getJSON(ctx, profileURL)
	if err != nil {
		return false, fmt.Errorf("read user profile config: %w", err)
	}
	if upc, ok := cur["unmanagedAttributePolicy"].(string); ok && upc == unmanagedPolicy {
		return false, nil
	}
	cur["unmanagedAttributePolicy"] = unmanagedPolicy
	if err := kc.putJSON(ctx, profileURL, cur); err != nil {
		return false, fmt.Errorf("set unmanagedAttributePolicy=%s: %w", unmanagedPolicy, err)
	}
	return true, nil
}

// VerifyUnmanagedAttributes re-reads the user-profile config and confirms the
// policy is ADMIN_EDIT — the verify-after for realm-init. Reading the value back
// (rather than trusting the PUT's 2xx) is what makes a botched init impossible
// to miss, the same discipline direct mode applies to its minted token.
func (kc *keycloakClient) VerifyUnmanagedAttributes(ctx context.Context) error {
	profileURL := kc.base + "/admin/realms/" + url.PathEscape(kc.realm) + "/users/profile"
	cur, err := kc.getJSON(ctx, profileURL)
	if err != nil {
		return fmt.Errorf("re-read user profile config: %w", err)
	}
	if upc, _ := cur["unmanagedAttributePolicy"].(string); upc != unmanagedPolicy {
		return fmt.Errorf("unmanagedAttributePolicy is %q, want %q", upc, unmanagedPolicy)
	}
	return nil
}

// UserByUsername returns the Keycloak user id for username, or "" if none.
// Used for idempotency — re-running on an existing user must say so cleanly.
func (kc *keycloakClient) UserByUsername(ctx context.Context, username string) (string, error) {
	u := kc.base + "/admin/realms/" + url.PathEscape(kc.realm) + "/users?exact=true&username=" + url.QueryEscape(username)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	req.Header.Set("Authorization", "Bearer "+kc.token)
	resp, err := kc.http.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("list users returned %d: %s", resp.StatusCode, errorDescription(body))
	}
	var users []struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&users); err != nil {
		return "", err
	}
	if len(users) == 0 {
		return "", nil
	}
	return users[0].ID, nil
}

// CreateUser creates the Keycloak user and returns its id. The caller must have
// already enabled unmanaged attributes; the attributes + lastName + password are
// set in this single create call (one shot, the brief's requirement).
func (kc *keycloakClient) CreateUser(ctx context.Context, u kcUser) (string, error) {
	usersURL := kc.base + "/admin/realms/" + url.PathEscape(kc.realm) + "/users"
	body, err := json.Marshal(u)
	if err != nil {
		return "", err
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, usersURL, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+kc.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := kc.http.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated {
		rb, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("create user returned %d: %s", resp.StatusCode, errorDescription(rb))
	}
	// Keycloak returns the new user's URL in Location; the id is its last segment.
	loc := resp.Header.Get("Location")
	if i := strings.LastIndex(loc, "/"); i >= 0 && i+1 < len(loc) {
		return loc[i+1:], nil
	}
	// Fall back to a lookup if Location was absent.
	return kc.UserByUsername(ctx, u.Username)
}

// DeleteUser removes a Keycloak user by id — used by the live-test cleanup and
// by direct mode's rollback if the DB step fails after the user was created.
func (kc *keycloakClient) DeleteUser(ctx context.Context, userID string) error {
	u := kc.base + "/admin/realms/" + url.PathEscape(kc.realm) + "/users/" + url.PathEscape(userID)
	req, _ := http.NewRequestWithContext(ctx, http.MethodDelete, u, nil)
	req.Header.Set("Authorization", "Bearer "+kc.token)
	resp, err := kc.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("delete user returned %d: %s", resp.StatusCode, errorDescription(body))
	}
	return nil
}

// ArmPasswordReset adds the UPDATE_PASSWORD required action so the user must set
// their OWN password at first login — the handed-over/generated password then
// works exactly once. Call it AFTER verify-after: the required action blocks the
// password grant the verify step uses, so the order matters. GET-merge-PUT to
// preserve the rest of the user representation.
func (kc *keycloakClient) ArmPasswordReset(ctx context.Context, userID string) error {
	userURL := kc.base + "/admin/realms/" + url.PathEscape(kc.realm) + "/users/" + url.PathEscape(userID)
	cur, err := kc.getJSON(ctx, userURL)
	if err != nil {
		return fmt.Errorf("read user before arming the password reset: %w", err)
	}
	cur["requiredActions"] = []string{"UPDATE_PASSWORD"}
	if err := kc.putJSON(ctx, userURL, cur); err != nil {
		return fmt.Errorf("arm UPDATE_PASSWORD required action: %w", err)
	}
	return nil
}

// getJSON GETs a JSON object from an admin endpoint.
func (kc *keycloakClient) getJSON(ctx context.Context, u string) (map[string]any, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	req.Header.Set("Authorization", "Bearer "+kc.token)
	resp, err := kc.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("GET %s returned %d: %s", u, resp.StatusCode, errorDescription(body))
	}
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// putJSON PUTs a JSON object to an admin endpoint.
func (kc *keycloakClient) putJSON(ctx context.Context, u string, payload map[string]any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPut, u, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+kc.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := kc.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		rb, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("PUT %s returned %d: %s", u, resp.StatusCode, errorDescription(rb))
	}
	return nil
}

// errorDescription pulls a human-readable message out of a Keycloak error body
// without echoing any secret the caller might have sent. Falls back to a
// trimmed raw body when the shape is unfamiliar.
func errorDescription(body []byte) string {
	var e struct {
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
		ErrorMessage     string `json:"errorMessage"`
	}
	if json.Unmarshal(body, &e) == nil {
		switch {
		case e.ErrorMessage != "":
			return e.ErrorMessage
		case e.ErrorDescription != "":
			return e.ErrorDescription
		case e.Error != "":
			return e.Error
		}
	}
	s := strings.TrimSpace(string(body))
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}
