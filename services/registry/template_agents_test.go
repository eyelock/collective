// template_agents_test.go — seam tests for the ADR-0095 endpoints: the
// partner-side hide/unhide, the admin seed-templates-to-partner escape hatch,
// and the template-edit gate (a template is a collective-scoped agent, so the
// ADR-0094 agent:manage_collective gate is the template-edit gate).
package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// --- fake templateStore -------------------------------------------------------

type fakeTemplateStore struct {
	seeded  []string
	skipped []string
	err     error

	// recorded
	calledCID     string
	calledPartner string
	calledWS      string
}

func (f *fakeTemplateStore) SeedTemplatesToPartner(_ context.Context, cid, partnerID, workspaceID string) ([]string, []string, error) {
	f.calledCID, f.calledPartner, f.calledWS = cid, partnerID, workspaceID
	return f.seeded, f.skipped, f.err
}

// --- test wiring --------------------------------------------------------------

const vTemplateAgentID = "44444444-4444-4444-4444-444444444444"

func templateServer(ws workspaceStore, ts templateStore, allowed bool) *server {
	return &server{
		logger:      discardLogger(),
		collectives: fakeResolver{id: "c-uuid"},
		rbac:        &fakeRBAC{hasAllowed: allowed},
		workspaces:  ws,
		templates:   ts,
	}
}

// --- hide / unhide ------------------------------------------------------------

func TestHandleHideAgent(t *testing.T) {
	const path = "/?collective_id=c0&caller=" + vCaller
	idPath := map[string]string{"id": vTemplateAgentID}

	t.Run("hide a partner copy → 200, store called with hidden=true", func(t *testing.T) {
		ws := &fakeWorkspaceStore{agentScope: "partner", scopeWsID: "ws-uuid"}
		rec := httptest.NewRecorder()
		templateServer(ws, &fakeTemplateStore{}, true).
			handleHideAgent(rec, req(http.MethodPost, path, "", idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
		}
		if !ws.setHiddenCalled || !ws.setHidden {
			t.Errorf("store not called with hidden=true: called=%v hidden=%v", ws.setHiddenCalled, ws.setHidden)
		}
		if !strings.Contains(rec.Body.String(), `"hidden":true`) {
			t.Errorf("body missing hidden:true — got %s", rec.Body.String())
		}
	})

	t.Run("unhide clears the mark → 200, store called with hidden=false", func(t *testing.T) {
		ws := &fakeWorkspaceStore{agentScope: "partner", scopeWsID: "ws-uuid"}
		rec := httptest.NewRecorder()
		templateServer(ws, &fakeTemplateStore{}, true).
			handleUnhideAgent(rec, req(http.MethodPost, path, "", idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if !ws.setHiddenCalled || ws.setHidden {
			t.Errorf("store not called with hidden=false: called=%v hidden=%v", ws.setHiddenCalled, ws.setHidden)
		}
	})

	t.Run("collective agent → 400 (hide is the partner-copy affordance)", func(t *testing.T) {
		ws := &fakeWorkspaceStore{agentScope: "collective", scopeWsID: ""}
		rec := httptest.NewRecorder()
		templateServer(ws, &fakeTemplateStore{}, true).
			handleHideAgent(rec, req(http.MethodPost, path, "", idPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		if ws.setHiddenCalled {
			t.Error("store must not be called for a collective agent")
		}
	})

	t.Run("no agent:edit on the workspace → 403", func(t *testing.T) {
		ws := &fakeWorkspaceStore{agentScope: "partner", scopeWsID: "ws-uuid"}
		rec := httptest.NewRecorder()
		templateServer(ws, &fakeTemplateStore{}, false).
			handleHideAgent(rec, req(http.MethodPost, path, "", idPath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	t.Run("agent not found → 404", func(t *testing.T) {
		ws := &fakeWorkspaceStore{scopeErr: pgx.ErrNoRows}
		rec := httptest.NewRecorder()
		templateServer(ws, &fakeTemplateStore{}, true).
			handleHideAgent(rec, req(http.MethodPost, path, "", idPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("invalid agent id → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		templateServer(&fakeWorkspaceStore{}, &fakeTemplateStore{}, true).
			handleHideAgent(rec, req(http.MethodPost, path, "", map[string]string{"id": "not-a-uuid"}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("update lost a race with a delete → 404", func(t *testing.T) {
		ws := &fakeWorkspaceStore{agentScope: "partner", scopeWsID: "ws-uuid", setHiddenZero: true}
		rec := httptest.NewRecorder()
		templateServer(ws, &fakeTemplateStore{}, true).
			handleHideAgent(rec, req(http.MethodPost, path, "", idPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("scope lookup failure → 500", func(t *testing.T) {
		ws := &fakeWorkspaceStore{scopeErr: errors.New("db down")}
		rec := httptest.NewRecorder()
		templateServer(ws, &fakeTemplateStore{}, true).
			handleHideAgent(rec, req(http.MethodPost, path, "", idPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})

	t.Run("hide write failure → 500", func(t *testing.T) {
		ws := &fakeWorkspaceStore{agentScope: "partner", scopeWsID: "ws-uuid", setHiddenErr: errors.New("db down")}
		rec := httptest.NewRecorder()
		templateServer(ws, &fakeTemplateStore{}, true).
			handleHideAgent(rec, req(http.MethodPost, path, "", idPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}

// --- seed templates to partner --------------------------------------------------

func TestHandleSeedTemplates(t *testing.T) {
	const path = "/?collective_id=c0&caller=" + vCaller
	userPath := map[string]string{"username": "noor"}

	t.Run("admin seeds a partner → 200 with seeded + skipped", func(t *testing.T) {
		ws := &fakeWorkspaceStore{partnerID: "p-noor", resolveWsID: "ws-noor"}
		ts := &fakeTemplateStore{seeded: []string{"tell-me-a-joke"}, skipped: []string{"tell-me-a-secret"}}
		rec := httptest.NewRecorder()
		templateServer(ws, ts, true).
			handleSeedTemplates(rec, req(http.MethodPost, path, "", userPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
		}
		if ts.calledCID != "c-uuid" || ts.calledPartner != "p-noor" || ts.calledWS != "ws-noor" {
			t.Errorf("store called with (%s,%s,%s)", ts.calledCID, ts.calledPartner, ts.calledWS)
		}
		body := rec.Body.String()
		if !strings.Contains(body, `"seeded":["tell-me-a-joke"]`) || !strings.Contains(body, `"skipped":["tell-me-a-secret"]`) {
			t.Errorf("body missing seeded/skipped — got %s", body)
		}
	})

	t.Run("idempotent re-run reports everything skipped", func(t *testing.T) {
		ws := &fakeWorkspaceStore{partnerID: "p-noor", resolveWsID: "ws-noor"}
		ts := &fakeTemplateStore{seeded: []string{}, skipped: []string{"tell-me-a-joke", "tell-me-a-secret"}}
		rec := httptest.NewRecorder()
		templateServer(ws, ts, true).
			handleSeedTemplates(rec, req(http.MethodPost, path, "", userPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"seeded":[]`) {
			t.Errorf("re-run must seed nothing — got %s", rec.Body.String())
		}
	})

	t.Run("without agent:manage_collective → 403", func(t *testing.T) {
		ws := &fakeWorkspaceStore{partnerID: "p-noor", resolveWsID: "ws-noor"}
		ts := &fakeTemplateStore{}
		rec := httptest.NewRecorder()
		templateServer(ws, ts, false).
			handleSeedTemplates(rec, req(http.MethodPost, path, "", userPath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
		if ts.calledPartner != "" {
			t.Error("store must not be called when the gate refuses")
		}
	})

	t.Run("the gate is agent:manage_collective at collective scope", func(t *testing.T) {
		ws := &fakeWorkspaceStore{partnerID: "p-noor", resolveWsID: "ws-noor"}
		s := templateServer(ws, &fakeTemplateStore{}, false)
		s.rbac = &fakeRBAC{hasFn: func(perm, scopeType, _ string) (bool, error) {
			return perm == "agent:manage_collective" && scopeType == ScopeCollective, nil
		}}
		rec := httptest.NewRecorder()
		s.handleSeedTemplates(rec, req(http.MethodPost, path, "", userPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (collective admin may seed)", rec.Code)
		}
	})

	t.Run("unknown partner → 404", func(t *testing.T) {
		ws := &fakeWorkspaceStore{partnerErr: pgx.ErrNoRows}
		rec := httptest.NewRecorder()
		templateServer(ws, &fakeTemplateStore{}, true).
			handleSeedTemplates(rec, req(http.MethodPost, path, "", userPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("partner without a workspace (associate) → 409", func(t *testing.T) {
		ws := &fakeWorkspaceStore{partnerID: "p-alex", resolveWsErr: pgx.ErrNoRows}
		rec := httptest.NewRecorder()
		templateServer(ws, &fakeTemplateStore{}, true).
			handleSeedTemplates(rec, req(http.MethodPost, path, "", userPath))
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
	})

	t.Run("store failure → 500", func(t *testing.T) {
		ws := &fakeWorkspaceStore{partnerID: "p-noor", resolveWsID: "ws-noor"}
		ts := &fakeTemplateStore{err: errors.New("db down")}
		rec := httptest.NewRecorder()
		templateServer(ws, ts, true).
			handleSeedTemplates(rec, req(http.MethodPost, path, "", userPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})

	t.Run("partner resolve failure → 500", func(t *testing.T) {
		ws := &fakeWorkspaceStore{partnerErr: errors.New("db down")}
		rec := httptest.NewRecorder()
		templateServer(ws, &fakeTemplateStore{}, true).
			handleSeedTemplates(rec, req(http.MethodPost, path, "", userPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})

	t.Run("workspace resolve failure → 500", func(t *testing.T) {
		ws := &fakeWorkspaceStore{partnerID: "p-noor", resolveWsErr: errors.New("db down")}
		rec := httptest.NewRecorder()
		templateServer(ws, &fakeTemplateStore{}, true).
			handleSeedTemplates(rec, req(http.MethodPost, path, "", userPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}

// --- template edit gate ---------------------------------------------------------

// A template is a collective-scoped agent, so editing it (PATCH — description /
// system_prompt) routes through the ADR-0094 agent:manage_collective gate. A
// collective admin edits; a plain partner is refused; the edit only touches the
// template row (copy sync simply doesn't exist — nothing else is written).
func TestHandleUpdateAgent_templateGate(t *testing.T) {
	const path = "/?collective_id=c0&caller=" + vCaller
	idPath := map[string]string{"id": vTemplateAgentID}

	t.Run("collective admin edits the template description → 200", func(t *testing.T) {
		ws := &fakeWorkspaceStore{agentScope: "collective", scopeWsID: ""}
		s := templateServer(ws, &fakeTemplateStore{}, false)
		s.rbac = &fakeRBAC{hasFn: func(perm, scopeType, _ string) (bool, error) {
			return perm == "agent:manage_collective" && scopeType == ScopeCollective, nil
		}}
		rec := httptest.NewRecorder()
		s.handleUpdateAgent(rec, req(http.MethodPatch, path, `{"description":"a fresher demo"}`, idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
		}
		if ws.setDescription != "a fresher demo" {
			t.Errorf("description not stored: %q", ws.setDescription)
		}
	})

	t.Run("plain partner is refused → 403", func(t *testing.T) {
		ws := &fakeWorkspaceStore{agentScope: "collective", scopeWsID: ""}
		rec := httptest.NewRecorder()
		templateServer(ws, &fakeTemplateStore{}, false).
			handleUpdateAgent(rec, req(http.MethodPatch, path, `{"description":"nope"}`, idPath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})

	t.Run("description write failure → 500", func(t *testing.T) {
		ws := &fakeWorkspaceStore{agentScope: "partner", scopeWsID: "ws-uuid", setDescriptionErr: errors.New("db down")}
		rec := httptest.NewRecorder()
		templateServer(ws, &fakeTemplateStore{}, true).
			handleUpdateAgent(rec, req(http.MethodPatch, path, `{"description":"x"}`, idPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}
