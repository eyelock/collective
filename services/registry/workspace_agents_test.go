package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestValidRuntimeURL(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"", true}, // empty = local/concierge path
		{"https://runtime.partner.example/agents/x", true},
		{"http://localhost:7600", true},
		{"ftp://runtime.example", false},
		{"runtime.example", false}, // no scheme
		{"https://", false},        // no host
		{"://nope", false},
		{"not a url at all", false},
	}
	for _, tc := range cases {
		if got := validRuntimeURL(tc.in); got != tc.want {
			t.Errorf("validRuntimeURL(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

// runtimePath is the standard agent-id path value for the runtime-update handler.
var runtimePath = map[string]string{"id": vAgent}

// ownedByCaller is an acl store whose AgentMeta reports vCaller as the owner —
// the owner-gate's happy path.
func ownedByCaller() *fakeACLStore { return &fakeACLStore{owner: vCaller, wsID: "w1"} }

func TestHandleUpdateAgentRuntime(t *testing.T) {
	const goodBody = `{"runtime_url":"https://runtime.partner.example/agents/x"}`

	t.Run("invalid agent_id → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(ownedByCaller(), &fakeWorkspaceStore{}, true).
			handleUpdateAgentRuntime(rec, req(http.MethodPut, q, goodBody, map[string]string{"id": "nope"}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status=%d", rec.Code)
		}
	})

	t.Run("agent not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{metaErr: pgx.ErrNoRows}, &fakeWorkspaceStore{}, true).
			handleUpdateAgentRuntime(rec, req(http.MethodPut, q, goodBody, runtimePath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status=%d", rec.Code)
		}
	})

	t.Run("meta lookup error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{metaErr: errors.New("boom")}, &fakeWorkspaceStore{}, true).
			handleUpdateAgentRuntime(rec, req(http.MethodPut, q, goodBody, runtimePath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status=%d", rec.Code)
		}
	})

	t.Run("non-owner → 403 (permission does not substitute for ownership)", func(t *testing.T) {
		rec := httptest.NewRecorder()
		// allowed=true proves the workspace permission is irrelevant: a different
		// owner still blocks even an otherwise-authorised caller.
		aclServer(&fakeACLStore{owner: "someone-else", wsID: "w1"}, &fakeWorkspaceStore{}, true).
			handleUpdateAgentRuntime(rec, req(http.MethodPut, q, goodBody, runtimePath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status=%d", rec.Code)
		}
	})

	t.Run("bad JSON → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(ownedByCaller(), &fakeWorkspaceStore{}, true).
			handleUpdateAgentRuntime(rec, req(http.MethodPut, q, "{bad", runtimePath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status=%d", rec.Code)
		}
	})

	t.Run("malformed runtime_url → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(ownedByCaller(), &fakeWorkspaceStore{}, true).
			handleUpdateAgentRuntime(rec, req(http.MethodPut, q, `{"runtime_url":"not a url"}`, runtimePath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status=%d", rec.Code)
		}
	})

	t.Run("update error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(ownedByCaller(), &fakeWorkspaceStore{updateRuntimeErr: errors.New("boom")}, true).
			handleUpdateAgentRuntime(rec, req(http.MethodPut, q, goodBody, runtimePath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status=%d", rec.Code)
		}
	})

	t.Run("no rows affected → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(ownedByCaller(), &fakeWorkspaceStore{updateRuntimeN: 0}, true).
			handleUpdateAgentRuntime(rec, req(http.MethodPut, q, goodBody, runtimePath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status=%d", rec.Code)
		}
	})

	t.Run("owner sets URL → 200, persisted verbatim", func(t *testing.T) {
		rec := httptest.NewRecorder()
		ws := &fakeWorkspaceStore{updateRuntimeN: 1}
		aclServer(ownedByCaller(), ws, true).
			handleUpdateAgentRuntime(rec, req(http.MethodPut, q, goodBody, runtimePath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d", rec.Code)
		}
		if ws.updatedRuntimeURL != "https://runtime.partner.example/agents/x" {
			t.Errorf("stored runtime_url = %q", ws.updatedRuntimeURL)
		}
	})

	t.Run("owner clears URL → 200, empty stored", func(t *testing.T) {
		rec := httptest.NewRecorder()
		ws := &fakeWorkspaceStore{updateRuntimeN: 1}
		aclServer(ownedByCaller(), ws, true).
			handleUpdateAgentRuntime(rec, req(http.MethodPut, q, `{"runtime_url":"  "}`, runtimePath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d", rec.Code)
		}
		if ws.updatedRuntimeURL != "" {
			t.Errorf("stored runtime_url = %q, want empty", ws.updatedRuntimeURL)
		}
	})
}

func TestHandleUpdateAgent(t *testing.T) {
	agentPath := map[string]string{"id": vAgent}

	t.Run("agent not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{}, &fakeWorkspaceStore{agentWsErr: pgx.ErrNoRows}, true).
			handleUpdateAgent(rec, req(http.MethodPatch, q, `{"system_prompt":"hi"}`, agentPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status=%d", rec.Code)
		}
	})

	t.Run("no permission → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{}, &fakeWorkspaceStore{agentWsID: "w1"}, false).
			handleUpdateAgent(rec, req(http.MethodPatch, q, `{"system_prompt":"hi"}`, agentPath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status=%d", rec.Code)
		}
	})

	t.Run("bad JSON → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{}, &fakeWorkspaceStore{agentWsID: "w1"}, true).
			handleUpdateAgent(rec, req(http.MethodPatch, q, "{bad", agentPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status=%d", rec.Code)
		}
	})

	t.Run("empty body → 400 nothing to update", func(t *testing.T) {
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{}, &fakeWorkspaceStore{agentWsID: "w1"}, true).
			handleUpdateAgent(rec, req(http.MethodPatch, q, `{}`, agentPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status=%d", rec.Code)
		}
	})

	t.Run("system_prompt update → 200, persisted", func(t *testing.T) {
		rec := httptest.NewRecorder()
		ws := &fakeWorkspaceStore{agentWsID: "w1"}
		aclServer(&fakeACLStore{}, ws, true).
			handleUpdateAgent(rec, req(http.MethodPatch, q, `{"system_prompt":"You are a helper."}`, agentPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if ws.setSystemPrompt != "You are a helper." {
			t.Errorf("stored system_prompt = %q", ws.setSystemPrompt)
		}
	})

	t.Run("system_prompt store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		ws := &fakeWorkspaceStore{agentWsID: "w1", setSystemPromptErr: errors.New("boom")}
		aclServer(&fakeACLStore{}, ws, true).
			handleUpdateAgent(rec, req(http.MethodPatch, q, `{"system_prompt":"hi"}`, agentPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status=%d", rec.Code)
		}
	})

	t.Run("requires_approval and system_prompt together → 200, both persisted", func(t *testing.T) {
		rec := httptest.NewRecorder()
		ws := &fakeWorkspaceStore{agentWsID: "w1"}
		aclServer(&fakeACLStore{}, ws, true).
			handleUpdateAgent(rec, req(http.MethodPatch, q,
				`{"requires_approval":true,"system_prompt":"Combined."}`, agentPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if !ws.setRequiresApproval {
			t.Error("requires_approval not persisted")
		}
		if ws.setSystemPrompt != "Combined." {
			t.Errorf("system_prompt = %q", ws.setSystemPrompt)
		}
	})
}

// ADR-0094 — editing a collective-owned agent (NULL workspace) is gated by
// agent:manage_collective at collective scope, NOT the workspace agent:edit.
func TestHandleUpdateAgent_collectiveScope(t *testing.T) {
	agentPath := map[string]string{"id": vAgent}

	t.Run("collective admin → 200", func(t *testing.T) {
		ws := &fakeWorkspaceStore{agentScope: "collective", scopeWsID: ""}
		s := aclServer(&fakeACLStore{}, ws, false)
		s.rbac = &fakeRBAC{hasFn: func(perm, scopeType, _ string) (bool, error) {
			return perm == "agent:manage_collective" && scopeType == ScopeCollective, nil
		}}
		rec := httptest.NewRecorder()
		s.handleUpdateAgent(rec, req(http.MethodPatch, q, `{"system_prompt":"new"}`, agentPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if ws.setSystemPrompt != "new" {
			t.Errorf("system_prompt = %q", ws.setSystemPrompt)
		}
	})

	t.Run("non-admin → 403 (workspace agent:edit does not apply)", func(t *testing.T) {
		ws := &fakeWorkspaceStore{agentScope: "collective", scopeWsID: ""}
		s := aclServer(&fakeACLStore{}, ws, true) // workspace perm would allow…
		s.rbac = &fakeRBAC{hasFn: func(perm, scopeType, _ string) (bool, error) {
			return false, nil // …but the collective perm is denied
		}}
		rec := httptest.NewRecorder()
		s.handleUpdateAgent(rec, req(http.MethodPatch, q, `{"system_prompt":"new"}`, agentPath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status=%d", rec.Code)
		}
	})

	t.Run("agent not found → 404", func(t *testing.T) {
		ws := &fakeWorkspaceStore{scopeErr: pgx.ErrNoRows}
		rec := httptest.NewRecorder()
		aclServer(&fakeACLStore{}, ws, true).
			handleUpdateAgent(rec, req(http.MethodPatch, q, `{"system_prompt":"x"}`, agentPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status=%d", rec.Code)
		}
	})
}
