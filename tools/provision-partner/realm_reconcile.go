package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// realm_reconcile.go — the ADR-0121 realm migration, codified. A realm IMPORT is
// boot-only, so an ALREADY-RUNNING realm (the existing prod box) won't pick up
// the new realm template. realm-init applies the two changes idempotently via the
// admin API, verify-after — this is the migration, not a runbook curl:
//
//   1. ensure the `collective-provisioner` confidential client exists with the
//      realm-management `manage-users` role on its service account (the gateway
//      uses it to create invited members' logins);
//   2. flip the `collective_id` protocol mapper on the public client(s) from a
//      per-user attribute mapper to a hardcoded realm-constant (= the realm name),
//      so every token carries collective_id without a per-user attribute.
//
// Both are no-ops when already in the target state.

const provisionerClientID = "collective-provisioner"

// getRaw GETs an admin endpoint and returns the raw body (for array responses
// that getJSON's map decode can't handle).
func (kc *keycloakClient) getRaw(ctx context.Context, u string) ([]byte, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	req.Header.Set("Authorization", "Bearer "+kc.token)
	resp, err := kc.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s returned %d: %s", u, resp.StatusCode, errorDescription(body))
	}
	return body, nil
}

// postJSON POSTs a JSON object to an admin endpoint; returns the Location header
// (Keycloak puts the new resource id there on 201).
func (kc *keycloakClient) postJSON(ctx context.Context, u string, payload any) (location string, err error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+kc.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := kc.http.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		rb, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("POST %s returned %d: %s", u, resp.StatusCode, errorDescription(rb))
	}
	return resp.Header.Get("Location"), nil
}

// EnsureProvisionerClient creates the collective-provisioner service-account
// client (with the given secret) and grants it realm-management:manage-users, if
// absent. Idempotent: a no-op when the client already exists. Returns whether it
// created anything.
func (kc *keycloakClient) EnsureProvisionerClient(ctx context.Context, secret string) (changed bool, err error) {
	base := kc.base + "/admin/realms/" + url.PathEscape(kc.realm)

	existing, err := kc.getRaw(ctx, base+"/clients?clientId="+url.QueryEscape(provisionerClientID))
	if err != nil {
		return false, err
	}
	var found []map[string]any
	if err := json.Unmarshal(existing, &found); err != nil {
		return false, err
	}
	if len(found) > 0 {
		return false, nil // already present
	}

	if _, err := kc.postJSON(ctx, base+"/clients", map[string]any{
		"clientId":                  provisionerClientID,
		"enabled":                   true,
		"protocol":                  "openid-connect",
		"publicClient":              false,
		"secret":                    secret,
		"serviceAccountsEnabled":    true,
		"standardFlowEnabled":       false,
		"directAccessGrantsEnabled": false,
		"fullScopeAllowed":          true, // surfaces manage-users in the token (else resource_access is empty → 403)
	}); err != nil {
		return false, fmt.Errorf("create provisioner client: %w", err)
	}

	// Resolve the new client's uuid + its service-account user.
	cl, err := kc.getRaw(ctx, base+"/clients?clientId="+url.QueryEscape(provisionerClientID))
	if err != nil {
		return false, err
	}
	var clients []map[string]any
	if err := json.Unmarshal(cl, &clients); err != nil || len(clients) == 0 {
		return false, fmt.Errorf("provisioner client not found after create")
	}
	clientUUID, _ := clients[0]["id"].(string)

	saUser, err := kc.getJSON(ctx, base+"/clients/"+url.PathEscape(clientUUID)+"/service-account-user")
	if err != nil {
		return false, fmt.Errorf("service-account user: %w", err)
	}
	saUserID, _ := saUser["id"].(string)

	// realm-management client + its manage-users role.
	rm, err := kc.getRaw(ctx, base+"/clients?clientId=realm-management")
	if err != nil {
		return false, err
	}
	var rmClients []map[string]any
	if err := json.Unmarshal(rm, &rmClients); err != nil || len(rmClients) == 0 {
		return false, fmt.Errorf("realm-management client not found")
	}
	rmUUID, _ := rmClients[0]["id"].(string)

	roleBody, err := kc.getJSON(ctx, base+"/clients/"+url.PathEscape(rmUUID)+"/roles/manage-users")
	if err != nil {
		return false, fmt.Errorf("manage-users role: %w", err)
	}

	if _, err := kc.postJSON(ctx,
		base+"/users/"+url.PathEscape(saUserID)+"/role-mappings/clients/"+url.PathEscape(rmUUID),
		[]map[string]any{{"id": roleBody["id"], "name": roleBody["name"]}}); err != nil {
		return false, fmt.Errorf("assign manage-users: %w", err)
	}
	return true, nil
}

// EnsureHardcodedCollectiveMapper flips the collective_id protocol mapper on every
// client that has one from a per-user attribute mapper to a hardcoded constant
// (the realm name). Idempotent: clients already hardcoded are skipped.
func (kc *keycloakClient) EnsureHardcodedCollectiveMapper(ctx context.Context) (changed int, err error) {
	base := kc.base + "/admin/realms/" + url.PathEscape(kc.realm)
	raw, err := kc.getRaw(ctx, base+"/clients")
	if err != nil {
		return 0, err
	}
	var clients []map[string]any
	if err := json.Unmarshal(raw, &clients); err != nil {
		return 0, err
	}
	for _, c := range clients {
		clientUUID, _ := c["id"].(string)
		mraw, err := kc.getRaw(ctx, base+"/clients/"+url.PathEscape(clientUUID)+"/protocol-mappers/models")
		if err != nil {
			return changed, err
		}
		var mappers []map[string]any
		if err := json.Unmarshal(mraw, &mappers); err != nil {
			return changed, err
		}
		for _, m := range mappers {
			if m["name"] != "collective_id" {
				continue
			}
			if m["protocolMapper"] == "oidc-hardcoded-claim-mapper" {
				continue // already migrated
			}
			mid, _ := m["id"].(string)
			m["protocolMapper"] = "oidc-hardcoded-claim-mapper"
			m["config"] = map[string]any{
				"claim.value":          kc.realm, // realm == collective slug
				"claim.name":           "collective_id",
				"jsonType.label":       "String",
				"id.token.claim":       "true",
				"access.token.claim":   "true",
				"userinfo.token.claim": "true",
			}
			if err := kc.putJSON(ctx, base+"/clients/"+url.PathEscape(clientUUID)+"/protocol-mappers/models/"+url.PathEscape(mid), m); err != nil {
				return changed, fmt.Errorf("update collective_id mapper on client %v: %w", c["clientId"], err)
			}
			changed++
		}
	}
	return changed, nil
}
