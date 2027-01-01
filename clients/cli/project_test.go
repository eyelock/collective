package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// projectTestServer stands up an httptest server that answers every request
// with a 2xx JSON body, points the registry + gateway env at it, and writes a
// token — so the cmdProject* functions exercise their full flag-parse → call →
// printOrFail path without a live stack.
func projectTestServer(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// The nested "project" object satisfies resolveProjectID (slug → UUID via
		// the registry overview); the flat fields satisfy the other verbs.
		_, _ = w.Write([]byte(`{"status":"ok","project_id":"p1","task_id":"t1","ticket_id":"t1","suggested":false,"project":{"project_id":"00000000-0000-0000-0000-000000000001"}}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("REGISTRY_URL", srv.URL)
	t.Setenv("GATEWAY_URL", srv.URL)
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := saveToken(makeJWT(t, map[string]any{"partner_id": "p-1", "collective_id": "c0"})); err != nil {
		t.Fatalf("saveToken: %v", err)
	}
}

func TestCmdProjectDispatch(t *testing.T) {
	projectTestServer(t)
	t.Run("missing subcommand", func(t *testing.T) {
		if err := cmdProject(nil); err == nil {
			t.Error("expected error for missing subcommand")
		}
	})
	t.Run("unknown subcommand", func(t *testing.T) {
		if err := cmdProject([]string{"frobnicate"}); err == nil {
			t.Error("expected error for unknown subcommand")
		}
	})
}

func TestCmdProjectHappyPaths(t *testing.T) {
	projectTestServer(t)
	cases := []struct {
		name string
		args []string
	}{
		{"list", []string{"list"}},
		{"create", []string{"create", "-slug", "demo", "-name", "Demo"}},
		{"show", []string{"show", "demo"}},
		{"suggest", []string{"suggest"}},
		{"member add", []string{"member", "add", "-role", "project.member", "demo", "noor"}},
		{"member remove", []string{"member", "remove", "demo", "noor"}},
		{"agent add", []string{"agent", "add", "demo", "10000000-0000-0000-0000-000000000003"}},
		{"agent remove", []string{"agent", "remove", "demo", "10000000-0000-0000-0000-000000000003"}},
		{"task add", []string{"task", "add", "demo", "-title", "Draft", "-description", "Do it", "-assignee-agent", "a1"}},
		{"task status", []string{"task", "status", "demo", "t1", "done"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := cmdProject(tc.args); err != nil {
				t.Errorf("cmdProject(%v) = %v, want nil", tc.args, err)
			}
		})
	}
}

func TestCmdProjectValidation(t *testing.T) {
	projectTestServer(t)
	cases := []struct {
		name string
		args []string
	}{
		{"create needs slug+name", []string{"create", "-slug", "demo"}},
		{"show needs slug", []string{"show"}},
		{"member missing sub", []string{"member"}},
		{"member add too few args", []string{"member", "add", "demo"}},
		{"member remove too few args", []string{"member", "remove", "demo"}},
		{"agent missing sub", []string{"agent"}},
		{"agent add too few args", []string{"agent", "add", "demo"}},
		{"task missing sub", []string{"task"}},
		{"task add needs title", []string{"task", "add", "demo"}},
		{"task status too few args", []string{"task", "status", "demo", "t1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := cmdProject(tc.args); err == nil {
				t.Errorf("cmdProject(%v) = nil, want error", tc.args)
			}
		})
	}
}
