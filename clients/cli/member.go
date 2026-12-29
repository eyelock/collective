// Member offboarding CLI verbs (ADR-0142).
//
//	collective member deactivate <username>  — disable login + stamp deactivated_at
//	collective member reactivate <username>  — re-enable login + clear deactivated_at
//	collective member remove <username>      — hard delete (blocked if history exists)
//	collective member handles                — handles deactivated members hold, and past releases
//	collective member release-handle <id>    — let another member prove one of them
//
// All are collective:admin-gated. The first three hit the gateway's admin
// endpoints (KC side lives there), resolving the username to partner_id via the
// registry; the handle verbs are the registry's.
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

func cmdMember(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("member: missing subcommand (deactivate|reactivate|remove|handles|release-handle)")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "deactivate":
		return memberOffboard(rest, "deactivate")
	case "reactivate":
		return memberOffboard(rest, "reactivate")
	case "remove":
		return memberOffboard(rest, "remove")
	case "handles":
		return memberHandles()
	case "release-handle":
		return memberReleaseHandle(rest)
	default:
		return fmt.Errorf("member: unknown subcommand %q (deactivate|reactivate|remove|handles|release-handle)", sub)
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

func memberHandles() error {
	body, status, err := regCall(http.MethodGet, "/v1/admin/external-identities", nil, nil)
	if err != nil {
		return fmt.Errorf("member handles: %w", err)
	}
	switch status {
	case http.StatusOK:
	case http.StatusForbidden:
		return fmt.Errorf("member handles: collective admin required")
	default:
		return fmt.Errorf("member handles: unexpected status %d: %s", status, string(body))
	}
	var resp struct {
		Held []struct {
			ID          string `json:"identity_id"`
			Username    string `json:"username"`
			Adapter     string `json:"adapter"`
			Address     string `json:"address"`
			Integration string `json:"integration_name"`
		} `json:"held"`
		Released []struct {
			Username   string `json:"username"`
			Adapter    string `json:"adapter"`
			Address    string `json:"address"`
			Reason     string `json:"end_reason"`
			ReleasedBy string `json:"released_by"`
			ReleasedAt string `json:"released_at"`
		} `json:"released"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("member handles: %w", err)
	}
	if len(resp.Held) == 0 {
		fmt.Println("No deactivated member holds a handle.")
	} else {
		fmt.Println("Handles held by deactivated members:")
		for _, h := range resp.Held {
			where := ""
			if h.Integration != "" {
				where = " in " + h.Integration
			}
			fmt.Printf("  - %s  %s %s%s  held by %s\n", h.ID, h.Adapter, h.Address, where, h.Username)
		}
	}
	if len(resp.Released) > 0 {
		fmt.Println("Past releases:")
		for _, h := range resp.Released {
			fmt.Printf("  - %s  %s %s  held by %s, %s by %s\n", h.ReleasedAt, h.Adapter, h.Address,
				orRemoved(h.Username), h.Reason, orRemoved(h.ReleasedBy))
		}
	}
	return nil
}

// orRemoved names a member who may since have been removed.
func orRemoved(username string) string {
	if username == "" {
		return "a removed member"
	}
	return username
}

func memberReleaseHandle(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: collective member release-handle <id>")
	}
	body, status, err := regCall(http.MethodPost, "/v1/admin/external-identities/"+url.PathEscape(args[0])+"/release", nil, nil)
	if err != nil {
		return fmt.Errorf("member release-handle: %w", err)
	}
	switch status {
	case http.StatusOK:
		fmt.Println("Released. Another member can now prove the handle; messages already credited stay with the member who held it.")
		return nil
	case http.StatusForbidden:
		return fmt.Errorf("member release-handle: collective admin required")
	}
	var refusal struct {
		Reason string `json:"reason"`
	}
	if json.Unmarshal(body, &refusal) == nil && refusal.Reason != "" {
		return fmt.Errorf("member release-handle: %s", refusal.Reason)
	}
	return fmt.Errorf("member release-handle: unexpected status %d: %s", status, string(body))
}
