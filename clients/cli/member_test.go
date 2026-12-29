package main

import (
	"net/http"
	"strings"
	"testing"
)

func TestCmdMemberHandles(t *testing.T) {
	status, body := http.StatusOK, `{"held":[{"identity_id":"h1","username":"lee","adapter":"github","address":"octo-lee","integration_name":"c0 github"}],
		"released":[{"adapter":"slack","address":"U0OLD","end_reason":"released","released_by":"ada","released_at":"2026-06-02T09:00:00Z"}]}`
	var asked string
	bundleTestSetup(t, func(w http.ResponseWriter, r *http.Request) {
		asked = r.Method + " " + r.URL.Path
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})

	if err := cmdMember([]string{"handles"}); err != nil || asked != "GET /v1/admin/external-identities" {
		t.Fatalf("handles: %v, asked %q", err, asked)
	}
	status, body = http.StatusForbidden, `{}`
	if err := cmdMember([]string{"handles"}); err == nil || !strings.Contains(err.Error(), "admin required") {
		t.Errorf("not an admin: %v", err)
	}

	status, body = http.StatusOK, `{"status":"ok"}`
	if err := cmdMember([]string{"release-handle", "h1"}); err != nil || asked != "POST /v1/admin/external-identities/h1/release" {
		t.Errorf("release: %v, asked %q", err, asked)
	}
	status, body = http.StatusConflict, `{"status":"error","reason":"this member is active: they remove the link themselves"}`
	if err := cmdMember([]string{"release-handle", "h1"}); err == nil || !strings.Contains(err.Error(), "they remove the link themselves") {
		t.Errorf("active member: %v", err)
	}
	if err := cmdMember([]string{"release-handle"}); err == nil || !strings.Contains(err.Error(), "usage:") {
		t.Errorf("no id: %v", err)
	}
}
