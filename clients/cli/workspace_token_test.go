package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// tokenCLITestServer sets up a fake registry for workspace token CLI tests.
func tokenCLITestServer(t *testing.T, response string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("REGISTRY_URL", srv.URL)
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := saveToken(makeJWT(t, map[string]any{
		"partner_id":         "p-1",
		"collective_id":      "c0",
		"preferred_username": "alice",
	})); err != nil {
		t.Fatalf("saveToken: %v", err)
	}
}

// --- cmdWorkspaceToken dispatch -----------------------------------------------

func TestCmdWorkspaceToken_MissingSubcommand(t *testing.T) {
	tokenCLITestServer(t, `{}`)
	if err := cmdWorkspace([]string{"token"}); err == nil {
		t.Error("expected error for missing token subcommand")
	}
}

func TestCmdWorkspaceToken_UnknownSubcommand(t *testing.T) {
	tokenCLITestServer(t, `{}`)
	if err := cmdWorkspace([]string{"token", "frobnicate"}); err == nil {
		t.Error("expected error for unknown token subcommand")
	}
}

// --- cmdWorkspaceTokenCreate --------------------------------------------------

func TestCmdWorkspaceTokenCreate_HappyPath(t *testing.T) {
	tokenCLITestServer(t, `{"id":"tok-1","token":"cpt_abc","name":"ci","scope":"workspace:read","created_at":"2026-01-01T00:00:00Z"}`)
	if err := cmdWorkspace([]string{"token", "create", "-name", "ci"}); err != nil {
		t.Errorf("cmdWorkspace token create: %v", err)
	}
}

func TestCmdWorkspaceTokenCreate_WithScope(t *testing.T) {
	tokenCLITestServer(t, `{"id":"tok-1","token":"cpt_abc","name":"ci","scope":"workspace:write","created_at":"2026-01-01T00:00:00Z"}`)
	if err := cmdWorkspace([]string{
		"token", "create", "-name", "ci", "-scope", "workspace:write",
	}); err != nil {
		t.Errorf("cmdWorkspace token create with scope: %v", err)
	}
}

func TestCmdWorkspaceTokenCreate_WithExpiry(t *testing.T) {
	tokenCLITestServer(t, `{"id":"tok-1","token":"cpt_abc","name":"ci","scope":"workspace:read","created_at":"2026-01-01T00:00:00Z"}`)
	if err := cmdWorkspace([]string{
		"token", "create", "-name", "ci", "-expires", "2027-01-01T00:00:00Z",
	}); err != nil {
		t.Errorf("cmdWorkspace token create with expiry: %v", err)
	}
}

func TestCmdWorkspaceTokenCreate_MissingName(t *testing.T) {
	tokenCLITestServer(t, `{}`)
	if err := cmdWorkspace([]string{"token", "create"}); err == nil {
		t.Error("expected error when -name omitted")
	}
}

func TestCmdWorkspaceTokenCreate_RequiresToken(t *testing.T) {
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := cmdWorkspace([]string{"token", "create", "-name", "ci"}); err == nil {
		t.Error("expected error when not logged in")
	}
}

// --- cmdWorkspaceTokenList ----------------------------------------------------

func TestCmdWorkspaceTokenList_HappyPath(t *testing.T) {
	tokenCLITestServer(t, `{"tokens":[{"id":"tok-1","name":"ci","scope":"workspace:read","created_at":"2026-01-01T00:00:00Z"}]}`)
	if err := cmdWorkspace([]string{"token", "list"}); err != nil {
		t.Errorf("cmdWorkspace token list: %v", err)
	}
}

func TestCmdWorkspaceTokenList_Empty(t *testing.T) {
	tokenCLITestServer(t, `{"tokens":[]}`)
	if err := cmdWorkspace([]string{"token", "list"}); err != nil {
		t.Errorf("cmdWorkspace token list empty: %v", err)
	}
}

func TestCmdWorkspaceTokenList_RequiresToken(t *testing.T) {
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := cmdWorkspace([]string{"token", "list"}); err == nil {
		t.Error("expected error when not logged in")
	}
}

// --- cmdWorkspaceTokenRevoke --------------------------------------------------

func TestCmdWorkspaceTokenRevoke_HappyPath(t *testing.T) {
	tokenCLITestServer(t, `{"status":"ok"}`)
	if err := cmdWorkspace([]string{"token", "revoke", "-id", "tok-1"}); err != nil {
		t.Errorf("cmdWorkspace token revoke: %v", err)
	}
}

func TestCmdWorkspaceTokenRevoke_MissingID(t *testing.T) {
	tokenCLITestServer(t, `{}`)
	if err := cmdWorkspace([]string{"token", "revoke"}); err == nil {
		t.Error("expected error when -id omitted")
	}
}

func TestCmdWorkspaceTokenRevoke_RequiresToken(t *testing.T) {
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := cmdWorkspace([]string{"token", "revoke", "-id", "tok-1"}); err == nil {
		t.Error("expected error when not logged in")
	}
}
