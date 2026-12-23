// Member offboarding CLI verbs (ADR-0142).
//
//	collective member deactivate <username>  — disable login + stamp deactivated_at
//	collective member reactivate <username>  — re-enable login + clear deactivated_at
//	collective member remove <username>      — hard delete (blocked if history exists)
//
// All three are collective:admin-gated and hit the gateway's admin endpoints
// (KC side lives there). Username is resolved to partner_id via the registry.
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

func cmdMember(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("member: missing subcommand (deactivate|reactivate|remove)")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "deactivate":
		return memberOffboard(rest, "deactivate")
	case "reactivate":
		return memberOffboard(rest, "reactivate")
	case "remove":
		return memberOffboard(rest, "remove")
	default:
		return fmt.Errorf("member: unknown subcommand %q (deactivate|reactivate|remove)", sub)
	}
}

func memberOffboard(args []string, action string) error {
	if len(args) == 0 {
		return fmt.Errorf("member %s: username required", action)
	}
	username := args[0]

	// Resolve username → partner_id via GET /v1/partners/{username}/profile.
	raw, status, err := regCall(http.MethodGet, "/v1/partners/"+url.PathEscape(username)+"/profile", nil, nil)
	if err != nil {
		return fmt.Errorf("member %s: could not resolve %q: %w", action, username, err)
	}
	if status == http.StatusNotFound {
		return fmt.Errorf("member %s: member %q not found", action, username)
	}
	if status != http.StatusOK {
		return fmt.Errorf("member %s: registry returned %d", action, status)
	}
	var p struct {
		PartnerID string `json:"partner_id"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.PartnerID == "" {
		return fmt.Errorf("member %s: could not resolve partner_id for %q", action, username)
	}

	var (
		method string
		gwPath string
		okMsg  string
	)
	switch action {
	case "deactivate":
		method = http.MethodPost
		gwPath = "/v1/admin/members/" + url.PathEscape(p.PartnerID) + "/deactivate"
		okMsg = username + " deactivated — their login has been disabled."
	case "reactivate":
		method = http.MethodPost
		gwPath = "/v1/admin/members/" + url.PathEscape(p.PartnerID) + "/reactivate"
		okMsg = username + " reactivated — their login has been re-enabled."
	case "remove":
		method = http.MethodDelete
		gwPath = "/v1/admin/members/" + url.PathEscape(p.PartnerID)
		okMsg = username + " permanently removed."
	}

	body, status, err := gwCall(method, gwPath, nil)
	if err != nil {
		return fmt.Errorf("member %s: %w", action, err)
	}
	switch status {
	case http.StatusOK:
		fmt.Println(okMsg)
		return nil
	case http.StatusForbidden:
		return fmt.Errorf("member %s: collective admin required", action)
	case http.StatusConflict:
		if action == "remove" {
			return fmt.Errorf("member %s: %s has activity history and cannot be removed — deactivate instead", action, username)
		}
		return fmt.Errorf("member %s: conflict — already in that state", action)
	default:
		return fmt.Errorf("member %s: unexpected status %d: %s", action, status, string(body))
	}
}
