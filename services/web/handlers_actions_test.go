// handlers_actions_test.go — form submission + redirect handler tests.
// Shared test infra (newTestServer, newFake, ctxReq, etc.) is in seam_test.go.
package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ---- agent engagement handlers (redirect / error paths, no template) -------

func TestHandleStartReview(t *testing.T) {
	t.Run("missing fields → 400", func(t *testing.T) {
		s := newTestServer(t, nil, nil, nil)
		rec := httptest.NewRecorder()
		s.handleStartReview(rec, ctxReq(http.MethodPost, "/x", "topic=&text=", map[string]string{"id": "a1"}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code = %d", rec.Code)
		}
	})
	t.Run("gateway 200 with thread_id → 303 + bearer forwarded", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/interactions", http.StatusOK, `{"thread_id":"t-9"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleStartReview(rec, ctxReq(http.MethodPost, "/x", "topic=perf&text=please+review", map[string]string{"id": "a1"}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d", rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "/reviews/t-9" {
			t.Errorf("Location = %q", loc)
		}
		call := gw.lastTo(http.MethodPost, "/v1/interactions")
		if call == nil || call.id.Bearer != "test.jwt.token" {
			t.Errorf("bearer not forwarded: %+v", call)
		}
	})
	t.Run("gateway error → 502", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/interactions", http.StatusInternalServerError, "boom")
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleStartReview(rec, ctxReq(http.MethodPost, "/x", "topic=p&text=t", map[string]string{"id": "a1"}))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("code = %d", rec.Code)
		}
	})
	t.Run("200 without thread_id → 502", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/interactions", http.StatusOK, `{}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleStartReview(rec, ctxReq(http.MethodPost, "/x", "topic=p&text=t", map[string]string{"id": "a1"}))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("code = %d", rec.Code)
		}
	})
}

func TestHandleAskQuestion(t *testing.T) {
	t.Run("empty question → 400", func(t *testing.T) {
		s := newTestServer(t, nil, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAskQuestion(rec, ctxReq(http.MethodPost, "/x", "question=", map[string]string{"id": "a1"}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code = %d", rec.Code)
		}
	})
	t.Run("200 → 303 /notifications", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/interactions", http.StatusOK, `{}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleAskQuestion(rec, ctxReq(http.MethodPost, "/x", "question=why", map[string]string{"id": "a1"}))
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/notifications" {
			t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
	})
	t.Run("non-200 → 502", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/interactions", http.StatusForbidden, "no")
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleAskQuestion(rec, ctxReq(http.MethodPost, "/x", "question=why", map[string]string{"id": "a1"}))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("code = %d", rec.Code)
		}
	})
}

func TestHandleConsultancyIntent(t *testing.T) {
	t.Run("empty use_case → 400", func(t *testing.T) {
		s := newTestServer(t, nil, nil, nil)
		rec := httptest.NewRecorder()
		s.handleConsultancyIntent(rec, ctxReq(http.MethodPost, "/x", "use_case=", map[string]string{"id": "a1"}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code = %d", rec.Code)
		}
	})
	t.Run("200 → ack html", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/consultancies", http.StatusOK, `{}`)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleConsultancyIntent(rec, ctxReq(http.MethodPost, "/x", "use_case=audit&expected_value=high", map[string]string{"id": "a1"}))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "captured your interest") {
			t.Fatalf("code=%d body=%q", rec.Code, rec.Body.String())
		}
	})
	t.Run("non-200 → 502", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/consultancies", http.StatusInternalServerError, "x")
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleConsultancyIntent(rec, ctxReq(http.MethodPost, "/x", "use_case=audit", map[string]string{"id": "a1"}))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("code = %d", rec.Code)
		}
	})
}

func TestHandleCreateAgentForm(t *testing.T) {
	t.Run("200 with agent_id → 303 detail + JWT forwarded", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/workspaces/acme/agents", http.StatusOK, `{"agent_id":"ag-1"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleCreateAgentForm(rec, ctxReq(http.MethodPost, "/x", "name=Bot", map[string]string{"slug": "acme"}))
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/workspace/agents/ag-1" {
			t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
		// Registry now derives identity from the forwarded JWT (ADR-0031).
		call := reg.lastTo(http.MethodPost, "/v1/workspaces/acme/agents")
		if call == nil || call.id.Bearer != "test.jwt.token" {
			t.Errorf("registry JWT not forwarded: %+v", call)
		}
	})
	t.Run("200 without agent_id → 303 list", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/workspaces/acme/agents", http.StatusOK, `{}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleCreateAgentForm(rec, ctxReq(http.MethodPost, "/x", "name=Bot", map[string]string{"slug": "acme"}))
		if rec.Header().Get("Location") != "/workspace/agents" {
			t.Fatalf("loc = %q", rec.Header().Get("Location"))
		}
	})
	t.Run("non-200 → 502", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/workspaces/acme/agents", http.StatusBadRequest, "bad")
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleCreateAgentForm(rec, ctxReq(http.MethodPost, "/x", "name=Bot", map[string]string{"slug": "acme"}))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("code = %d", rec.Code)
		}
	})
}

func TestHandleWithdrawAgent(t *testing.T) {
	t.Run("registry 200 → 303 back to agent detail", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/agents/ag-1/withdraw", http.StatusOK,
			`{"status":"ok","agent_id":"ag-1","withdrawn_at":"2026-05-26T12:00:00Z"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleWithdrawAgent(rec, ctxReq(http.MethodPost, "/x", "", map[string]string{"slug": "kai", "id": "ag-1"}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d", rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "/workspace/agents/ag-1" {
			t.Errorf("Location = %q", loc)
		}
	})
	t.Run("registry error → 502", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/agents/ag-1/withdraw", http.StatusInternalServerError, "boom")
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleWithdrawAgent(rec, ctxReq(http.MethodPost, "/x", "", map[string]string{"slug": "kai", "id": "ag-1"}))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("code = %d", rec.Code)
		}
	})
	t.Run("registry 409 conflict (already withdrawn) → 303 back to detail", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/agents/ag-1/withdraw", http.StatusConflict,
			`{"status":"error","reason":"agent already withdrawn"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleWithdrawAgent(rec, ctxReq(http.MethodPost, "/x", "", map[string]string{"slug": "kai", "id": "ag-1"}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303 on conflict (already withdrawn)", rec.Code)
		}
	})
}

// ---- members / settings (redirect-on-success handlers) ---------------------

func TestHandleMembersAdd(t *testing.T) {
	reg := newFake().on(http.MethodPost, "/v1/workspaces/acme/members", http.StatusOK, `{}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleMembersAdd(rec, ctxReq(http.MethodPost, "/x", "username=bob", map[string]string{"slug": "acme"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code = %d", rec.Code)
	}
	// default role applied when none supplied
	call := reg.lastTo(http.MethodPost, "/v1/workspaces/acme/members")
	if call == nil || !strings.Contains(string(call.body), "workspace.co_admin") {
		t.Errorf("default role not applied: %s", call.body)
	}
}

func TestHandleSettingsDelete(t *testing.T) {
	t.Run("confirm mismatch → 400", func(t *testing.T) {
		s := newTestServer(t, nil, nil, nil)
		rec := httptest.NewRecorder()
		s.handleSettingsDelete(rec, ctxReq(http.MethodPost, "/x", "confirm_slug=nope", map[string]string{"slug": "acme"}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code = %d", rec.Code)
		}
	})
	t.Run("registry 409 → redirect to settings flash", func(t *testing.T) {
		reg := newFake().on(http.MethodDelete, "/v1/workspaces/acme", http.StatusConflict, "has agents")
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleSettingsDelete(rec, ctxReq(http.MethodPost, "/x", "confirm_slug=acme", map[string]string{"slug": "acme"}))
		if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "/settings?flash=") {
			t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
	})
	t.Run("success with force → 303 / + force rides query", func(t *testing.T) {
		reg := newFake().on(http.MethodDelete, "/v1/workspaces/acme", http.StatusOK, "{}")
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleSettingsDelete(rec, ctxReq(http.MethodPost, "/x", "confirm_slug=acme&force=on", map[string]string{"slug": "acme"}))
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
			t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
		call := reg.lastTo(http.MethodDelete, "/v1/workspaces/acme")
		if call == nil || !strings.Contains(call.path, "force=true") {
			t.Errorf("force not in path: %+v", call)
		}
	})
}

// ---- htmx fragment handlers (need templates) -------------------------------

func TestHandleAccessTest(t *testing.T) {
	t.Run("non-200 → 502", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/agents/a1/access/test", http.StatusForbidden, "x")
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAccessTest(rec, ctxReq(http.MethodPost, "/x", "caller_username=bob", map[string]string{"id": "a1"}))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("code = %d", rec.Code)
		}
	})
	t.Run("200 → fragment rendered", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/agents/a1/access/test", http.StatusOK, `{"allowed":true,"level":"converse"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAccessTest(rec, ctxReq(http.MethodPost, "/x", "caller_username=bob", map[string]string{"id": "a1"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d body=%s", rec.Code, rec.Body.String())
		}
	})
}

func TestHandleAgentACLPreview(t *testing.T) {
	reg := newFake().on(http.MethodPost, "/v1/agents/a1/acls/preview", http.StatusOK, `{"diff":[{"subject":"bob","change":"added"}]}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleAgentACLPreview(rec, ctxReq(http.MethodPost, "/x", "subject=bob&level=converse", map[string]string{"id": "a1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandleAgentACLPut(t *testing.T) {
	// The PUT resolves a friendly subject ("bob") to partner:<uuid> via the
	// effective list before forwarding, so the fake serves that lookup.
	const bobID = "00000000-0000-0000-0000-0000000000bb"
	effective := `{"effective":[{"username":"bob","partner_id":"` + bobID + `"}]}`

	t.Run("registry failure → error surfaced in panel (200, not silent)", func(t *testing.T) {
		reg := newFake().
			on(http.MethodGet, "/v1/agents/a1/acls/effective", http.StatusOK, effective).
			on(http.MethodPut, "/v1/agents/a1/acls", http.StatusInternalServerError, `{"reason":"boom"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentACLPut(rec, ctxReq(http.MethodPut, "/x", "subject=bob&level=full&reason=r", map[string]string{"id": "a1"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200 (error rendered into the htmx target)", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "boom") {
			t.Fatalf("expected registry reason surfaced, got %s", rec.Body.String())
		}
	})
	t.Run("unknown member → blocked before registry, error surfaced", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/agents/a1/acls/effective", http.StatusOK, `{"effective":[]}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentACLPut(rec, ctxReq(http.MethodPut, "/x", "subject=ghost&level=full", map[string]string{"id": "a1"}))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Unknown member") {
			t.Fatalf("want unknown-member error: code=%d body=%s", rec.Code, rec.Body.String())
		}
	})
	t.Run("success → acl panels fragment", func(t *testing.T) {
		reg := newFake().
			on(http.MethodGet, "/v1/agents/a1/acls/effective", http.StatusOK, effective).
			on(http.MethodPut, "/v1/agents/a1/acls", http.StatusOK, "{}")
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentACLPut(rec, ctxReq(http.MethodPut, "/x", "subject=bob&level=full&reason=r", map[string]string{"id": "a1"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d body=%s", rec.Code, rec.Body.String())
		}
	})
}
