package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// --- fake withdrawalStore ---------------------------------------------------

type fakeWithdrawalStore struct {
	agentName   string
	activeErr   error
	withdrawnAt time.Time
	withdrawErr error
}

func (f *fakeWithdrawalStore) IsAgentActive(_ context.Context, _, _ string) (string, error) {
	return f.agentName, f.activeErr
}
func (f *fakeWithdrawalStore) Withdraw(_ context.Context, _, _, _, _ string) (time.Time, error) {
	return f.withdrawnAt, f.withdrawErr
}

// --- test server wiring -----------------------------------------------------

const vWithdrawID = "33333333-3333-3333-3333-333333333333"

func withdrawServer(acl aclStore, w withdrawalStore, allowed bool) *server {
	// Default agent is partner-scoped (the historical fixture); collective-scope
	// cases override s.workspaces with a collective AgentScope. The marketplace
	// unpublish happens inside the store transaction (ADR-0055), so no
	// publicationStore is wired here.
	return &server{
		logger:      discardLogger(),
		collectives: fakeResolver{id: "c-uuid"},
		rbac:        &fakeRBAC{hasAllowed: allowed},
		acl:         acl,
		workspaces:  &fakeWorkspaceStore{agentScope: "partner", scopeWsID: "ws-uuid"},
		withdrawal:  w,
	}
}

// --- TestHandleWithdrawAgentRegistry ----------------------------------------

func TestHandleWithdrawAgentRegistry(t *testing.T) {
	const path = "/?collective_id=c0&caller=11111111-1111-1111-1111-111111111111"
	idPath := map[string]string{"id": vWithdrawID}
	goodACL := &fakeACLStore{owner: "owner-uuid", wsID: "ws-uuid"}
	ts := time.Date(2026, 5, 26, 12, 0, 0, 0, time.UTC)
	goodW := &fakeWithdrawalStore{agentName: "tell-me-a-joke", withdrawnAt: ts}

	t.Run("agent not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		withdrawServer(
			&fakeACLStore{metaErr: errors.New("not found")},
			goodW, true,
		).handleWithdrawAgent(rec, req(http.MethodPost, path, "", idPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("permission denied → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		withdrawServer(goodACL, goodW, false).
			handleWithdrawAgent(rec, req(http.MethodPost, path, "", idPath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	t.Run("already withdrawn → 409", func(t *testing.T) {
		rec := httptest.NewRecorder()
		withdrawServer(
			goodACL,
			&fakeWithdrawalStore{activeErr: errors.New("already withdrawn")},
			true,
		).handleWithdrawAgent(rec, req(http.MethodPost, path, "", idPath))
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
	})

	t.Run("withdrawal error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		withdrawServer(
			goodACL,
			&fakeWithdrawalStore{agentName: "x", withdrawErr: errors.New("db error")},
			true,
		).handleWithdrawAgent(rec, req(http.MethodPost, path, "", idPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})

	t.Run("success → 200 with status ok and agent_id", func(t *testing.T) {
		rec := httptest.NewRecorder()
		withdrawServer(goodACL, goodW, true).
			handleWithdrawAgent(rec, req(http.MethodPost, path, "", idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, `"status":"ok"`) {
			t.Errorf("body missing status:ok — got %s", body)
		}
		if !strings.Contains(body, vWithdrawID) {
			t.Errorf("body missing agent_id — got %s", body)
		}
	})

	// ADR-0094 — a collective-owned agent (NULL workspace, AgentMeta returns an
	// empty owner) is gated by agent:manage_collective at collective scope, not
	// the workspace agent:delete. A holder of the collective perm withdraws it.
	t.Run("collective agent → gated by agent:manage_collective", func(t *testing.T) {
		collectiveACL := &fakeACLStore{owner: "", wsID: ""} // no partner owner / workspace
		// Only agent:manage_collective at collective scope is allowed.
		s := withdrawServer(collectiveACL, goodW, false)
		s.rbac = &fakeRBAC{hasFn: func(perm, scopeType, _ string) (bool, error) {
			return perm == "agent:manage_collective" && scopeType == ScopeCollective, nil
		}}
		s.workspaces = &fakeWorkspaceStore{agentScope: "collective", scopeWsID: ""}
		rec := httptest.NewRecorder()
		s.handleWithdrawAgent(rec, req(http.MethodPost, path, "", idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (collective admin may withdraw)", rec.Code)
		}
	})

	// …and a partner WITHOUT the collective perm is refused, even though they
	// might hold a workspace agent:delete somewhere.
	t.Run("collective agent → non-admin refused 403", func(t *testing.T) {
		collectiveACL := &fakeACLStore{owner: "", wsID: ""}
		s := withdrawServer(collectiveACL, goodW, true) // workspace perm allowed…
		s.rbac = &fakeRBAC{hasFn: func(perm, scopeType, _ string) (bool, error) {
			// …but the collective perm is denied.
			return perm == "agent:manage_collective" && scopeType == ScopeCollective && false, nil
		}}
		s.workspaces = &fakeWorkspaceStore{agentScope: "collective", scopeWsID: ""}
		rec := httptest.NewRecorder()
		s.handleWithdrawAgent(rec, req(http.MethodPost, path, "", idPath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
}
