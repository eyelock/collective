package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAclSubjectDisplay(t *testing.T) {
	m := map[string]string{"uuid-1": "sam"}
	cases := map[string]string{
		"open":              "open",
		"collective":        "collective",
		"partner:uuid-1":    "sam",               // resolves to username
		"partner:uuid-gone": "partner:uuid-gone", // unknown → raw (orphaned)
	}
	for in, want := range cases {
		if got := aclSubjectDisplay(in, m); got != want {
			t.Errorf("aclSubjectDisplay(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHandleAgentDetail_memberPicker(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/workspaces/acme/agents", http.StatusOK, `{"agents":[{"agent_id":"a1","name":"Bot"}]}`)
	reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[{"partner_id":"uuid-1","username":"sam"}]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[{"partner_id":"uuid-1","username":"sam"}]}`)
	reg.on(http.MethodGet, "/v1/agents/a1/acls", http.StatusOK, `{"acls":[{"subject":"partner:uuid-1","level":"full"}]}`)
	reg.on(http.MethodGet, "/v1/agents/a1/acls/effective", http.StatusOK, `{"effective":[]}`)
	reg.on(http.MethodGet, "/v1/agents/a1/acls/history", http.StatusOK, `{"history":[]}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "id": "a1"}))

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	body := rec.Body.String()
	// "sam" is offered as a picker option (no raw UUID input)...
	if !strings.Contains(body, `value="sam"`) {
		t.Error("member should appear as a picker option")
	}
	// ...and the existing partner:<uuid> ACL preselects sam by name.
	if !strings.Contains(body, `value="sam" selected`) {
		t.Error("existing partner ACL should preselect the member by name")
	}
	if strings.Contains(body, `name="subject" aria-label="ACL subject" placeholder`) {
		t.Error("the free-text subject input should be gone (replaced by the picker)")
	}
}

// agentDetailReg returns a fake registry primed with the always-fetched
// agent-detail reads; only the agent row varies between tests.
func agentDetailReg(agentJSON string) *fakeCaller {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/workspaces/acme/agents", http.StatusOK, `{"agents":[`+agentJSON+`]}`)
	reg.on(http.MethodGet, "/v1/members", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[]}`)
	reg.on(http.MethodGet, "/v1/agents/a1/acls", http.StatusOK, `{"acls":[]}`)
	reg.on(http.MethodGet, "/v1/agents/a1/acls/effective", http.StatusOK, `{"effective":[]}`)
	reg.on(http.MethodGet, "/v1/agents/a1/acls/history", http.StatusOK, `{"history":[]}`)
	return reg
}

func TestHandleAgentDetail_safeguardsAndOwnerRuntime(t *testing.T) {
	// tUser == "alice" owns the agent, which is partner-hosted.
	reg := agentDetailReg(`{"agent_id":"a1","name":"Bot","owner_username":"alice","runtime_url":"https://runtime.example/x"}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/agents/a1/safeguards", http.StatusOK,
		`{"ai_declaration":"from an AI agent operated by alice","guidance_disclaimer":"general guidance only",`+
			`"source_attribution":{"agent":"Bot","owner_username":"alice"},`+
			`"escalation_path":{"method":"consultancy","description":"Request a consultancy engagement with alice."}}`)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "id": "a1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Consumer safeguards") || !strings.Contains(body, "operated by alice") {
		t.Error("safeguards preview should render the gateway-authored envelope")
	}
	if !strings.Contains(body, "partner-hosted") {
		t.Error("runtime mode should read partner-hosted")
	}
	if !strings.Contains(body, `value="https://runtime.example/x"`) {
		t.Error("owner should get the editable runtime form, prefilled with the current URL")
	}
}

func TestHandleAgentDetail_safeguardsNameTheCollective(t *testing.T) {
	reg := agentDetailReg(`{"agent_id":"a1","name":"Bot","owner_scope":"collective"}`)
	gw := newFake()
	gw.on(http.MethodGet, "/v1/agents/a1/safeguards", http.StatusOK,
		`{"ai_declaration":"d","source_attribution":{"agent":"Bot","owner_username":"","owner_scope":"collective"}}`)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "id": "a1"}))

	if !strings.Contains(rec.Body.String(), "run by <strong>the collective</strong>") {
		t.Error("source attribution should say the collective runs the agent")
	}
}

// Found missing during the S6 walkthrough: clicking "Designate" gave no
// feedback since nothing on the page read the grant back.
func TestHandleAgentDetail_ScheduleFrontDeskIndicator(t *testing.T) {
	t.Run("this agent currently holds the grant", func(t *testing.T) {
		reg := agentDetailReg(`{"agent_id":"a1","name":"Bot","owner_username":"alice"}`)
		gw := newFake().on(http.MethodGet, "/v1/schedule/agent-grant", http.StatusOK, `{"status":"ok","agent_id":"a1"}`)
		s := newTestServer(t, reg, gw, nil)
		rec := httptest.NewRecorder()
		s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "id": "a1"}))
		body := rec.Body.String()
		if !strings.Contains(body, "Your current scheduling front desk") {
			t.Error("expected the granted indicator to render")
		}
		if strings.Contains(body, "Designate as scheduling front desk") {
			t.Error("the Designate button should be replaced by the indicator once granted")
		}
	})
	t.Run("a different agent holds the grant", func(t *testing.T) {
		reg := agentDetailReg(`{"agent_id":"a1","name":"Bot","owner_username":"alice"}`)
		gw := newFake().on(http.MethodGet, "/v1/schedule/agent-grant", http.StatusOK, `{"status":"ok","agent_id":"a2"}`)
		s := newTestServer(t, reg, gw, nil)
		rec := httptest.NewRecorder()
		s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "id": "a1"}))
		body := rec.Body.String()
		if strings.Contains(body, "Your current scheduling front desk") {
			t.Error("this agent doesn't hold the grant, indicator should not render")
		}
		if !strings.Contains(body, "Designate as scheduling front desk") {
			t.Error("the Designate button should still be offered")
		}
	})
}

func TestHandleAgentDetail_runtimeReadOnlyForNonOwner(t *testing.T) {
	// Agent owned by bob; tUser alice is not the owner → no editable form.
	reg := agentDetailReg(`{"agent_id":"a1","name":"Bot","owner_username":"bob"}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "id": "a1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "platform-hosted") {
		t.Error("a runtime-less agent should read platform-hosted")
	}
	if !strings.Contains(body, "Only the agent's owner can change") {
		t.Error("non-owner should see the read-only runtime note")
	}
	if strings.Contains(body, `name="runtime_url"`) {
		t.Error("non-owner must not get the editable runtime input")
	}
}

func TestHandleAgentDetail_ownedTasks(t *testing.T) {
	t.Run("renders the agent's tasks", func(t *testing.T) {
		reg := agentDetailReg(`{"agent_id":"a1","name":"Bot","owner_username":"alice"}`)
		gw := newFake()
		gw.on(http.MethodGet, "/v1/tickets", http.StatusOK,
			`[{"ticket_id":"t9","title":"Audit the guest list","status":"todo","lifecycle":"draft","project_name":"Catering"}]`)
		s := newTestServer(t, reg, gw, nil)

		rec := httptest.NewRecorder()
		s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "id": "a1"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("code=%d", rec.Code)
		}
		// The tickets fetch carries this agent's id as assignee_agent.
		last := gw.lastTo(http.MethodGet, "/v1/tickets")
		if last == nil || !strings.Contains(last.path, "assignee_agent=a1") {
			t.Fatalf("expected a /v1/tickets call scoped to assignee_agent=a1, got %v", last)
		}
		body := rec.Body.String()
		for _, want := range []string{"Tasks this agent owns", "Audit the guest list", "/collab/task/t9", "Catering"} {
			if !strings.Contains(body, want) {
				t.Errorf("agent detail missing %q", want)
			}
		}
	})

	t.Run("empty state when the agent owns no tasks", func(t *testing.T) {
		reg := agentDetailReg(`{"agent_id":"a1","name":"Bot","owner_username":"alice"}`)
		gw := newFake()
		gw.on(http.MethodGet, "/v1/tickets", http.StatusOK, `[]`)
		s := newTestServer(t, reg, gw, nil)

		rec := httptest.NewRecorder()
		s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "id": "a1"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("code=%d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "No tasks are assigned to this agent") {
			t.Errorf("expected the owned-tasks empty state")
		}
	})
}

func TestHandleAgentDetail_activityUsage(t *testing.T) {
	t.Run("renders this agent's usage rollup scoped to its id", func(t *testing.T) {
		reg := agentDetailReg(`{"agent_id":"a1","name":"Bot","owner_username":"alice"}`)
		meter := newFake()
		meter.on(http.MethodGet, "/v1/usage", http.StatusOK,
			`{"results":[{"period_day":"2026-06-01","caller_username":"sam","status":"ok","interaction_count":3}]}`)
		s := newTestServer(t, reg, nil, meter)

		rec := httptest.NewRecorder()
		s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "id": "a1"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("code=%d", rec.Code)
		}
		// The usage read carries this agent's id.
		last := meter.lastTo(http.MethodGet, "/v1/usage")
		if last == nil || !strings.Contains(last.path, "agent=a1") {
			t.Fatalf("expected a /v1/usage call scoped to agent=a1, got %v", last)
		}
		body := rec.Body.String()
		for _, want := range []string{"Usage rollup", "2026-06-01", "sam"} {
			if !strings.Contains(body, want) {
				t.Errorf("activity tab missing %q", want)
			}
		}
	})

	t.Run("empty state when the agent has no usage", func(t *testing.T) {
		reg := agentDetailReg(`{"agent_id":"a1","name":"Bot","owner_username":"alice"}`)
		meter := newFake()
		meter.on(http.MethodGet, "/v1/usage", http.StatusOK, `{"results":[]}`)
		s := newTestServer(t, reg, nil, meter)

		rec := httptest.NewRecorder()
		s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "id": "a1"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("code=%d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "No activity yet") {
			t.Errorf("expected the activity empty state")
		}
	})
}

// TestHandleAgentDetail_tabStructure guards the tab/panel contract: exactly one
// Basecoat tab group (role="tablist"), the expected tabs in order, and a matching
// role="tabpanel" for each tab so the switching JS has something to show/hide.
func TestHandleAgentDetail_tabStructure(t *testing.T) {
	reg := agentDetailReg(`{"agent_id":"a1","name":"Bot","owner_username":"alice"}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "id": "a1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	body := rec.Body.String()

	if n := strings.Count(body, `role="tablist"`); n != 1 {
		t.Fatalf("expected exactly one tablist group, got %d", n)
	}

	// alice owns the agent → the danger Withdraw tab is present too.
	wantTabs := []string{"setup", "engage", "skills", "permissions", "compliance", "activity", "withdraw"}
	for _, tab := range wantTabs {
		if !strings.Contains(body, `aria-controls="`+tab+`"`) {
			t.Errorf("missing tab aria-controls=%q", tab)
		}
		if !strings.Contains(body, `role="tabpanel" id="`+tab+`"`) {
			t.Errorf("missing matching tabpanel for %q", tab)
		}
	}
	// Tab order: each must appear before the next in source order.
	prev := -1
	for _, tab := range wantTabs {
		at := strings.Index(body, `aria-controls="`+tab+`"`)
		if at <= prev {
			t.Errorf("tab %q out of order (idx %d, prev %d)", tab, at, prev)
		}
		prev = at
	}
}

// The owner's Promote affordance (ADR-0109) is gated on the agent's name still
// being free at the collective — a per-partner template copy (ADR-0095) shares
// its name with the collective template, so it can't be re-nominated.
func TestHandleAgentDetail_promoteGatedByCollectiveName(t *testing.T) {
	t.Run("collective agent of same name → no Promote tab, Withdraw stays", func(t *testing.T) {
		reg := agentDetailReg(`{"agent_id":"a1","name":"Bot","owner_username":"alice"}`)
		reg.on(http.MethodGet, "/v1/agents", http.StatusOK,
			`[{"agent_id":"c9","name":"Bot","owner_scope":"collective"}]`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "id": "a1"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("code=%d", rec.Code)
		}
		body := rec.Body.String()
		if strings.Contains(body, `aria-controls="promote"`) {
			t.Error("Promote tab should be hidden when a collective agent of this name exists")
		}
		if strings.Contains(body, `role="tabpanel" id="promote"`) {
			t.Error("Promote panel should be absent too")
		}
		if !strings.Contains(body, `aria-controls="withdraw"`) {
			t.Error("Withdraw should still be present — only Promote is gated")
		}
	})

	t.Run("name free at collective → Promote tab present", func(t *testing.T) {
		reg := agentDetailReg(`{"agent_id":"a1","name":"Bot","owner_username":"alice"}`)
		reg.on(http.MethodGet, "/v1/agents", http.StatusOK,
			`[{"agent_id":"a1","name":"Bot","owner_scope":"partner","owner_username":"alice"}]`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "id": "a1"}))
		if !strings.Contains(rec.Body.String(), `aria-controls="promote"`) {
			t.Error("Promote tab should be present when the name is free at the collective")
		}
	})
}

// The Promote tab remembers an in-flight nomination (ADR-0109): a revisit shows
// "under review" instead of re-offering the form.
func TestHandleAgentDetail_promoteUnderReview(t *testing.T) {
	t.Run("pending nomination → under-review panel, no form", func(t *testing.T) {
		reg := agentDetailReg(`{"agent_id":"a1","name":"Bot","owner_username":"alice"}`)
		reg.on(http.MethodGet, "/v1/agents/a1/ownership-transfers", http.StatusOK,
			`{"nomination":{"nomination_id":"n1","is_template":true,"rationale":"shared value","status":"pending","created_at":"2026-06-16T10:00:00Z"}}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "id": "a1"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("code=%d", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "Under review for collective ownership") {
			t.Error("expected the under-review heading")
		}
		if !strings.Contains(body, "Pending review") {
			t.Error("expected the pending-review badge")
		}
		if !strings.Contains(body, "Per-partner template") {
			t.Error("proposed kind should reflect is_template")
		}
		if strings.Contains(body, `action="/workspace/agents/a1/nominate"`) {
			t.Error("the nominate form should be hidden while a nomination is pending")
		}
	})

	t.Run("no pending nomination → form shown", func(t *testing.T) {
		reg := agentDetailReg(`{"agent_id":"a1","name":"Bot","owner_username":"alice"}`)
		reg.on(http.MethodGet, "/v1/agents/a1/ownership-transfers", http.StatusOK, `{"nomination":null}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "id": "a1"}))
		if !strings.Contains(rec.Body.String(), `action="/workspace/agents/a1/nominate"`) {
			t.Error("the nominate form should show when nothing is pending")
		}
	})
}

// A private agent (no open/collective ACL) must surface an explicit exposure
// confirmation on the Promote form (#257) so offering it up is never a stray
// click; a shared agent skips it. The registry stays the authoritative guard.
func TestHandleAgentDetail_promotePrivacyConfirm(t *testing.T) {
	t.Run("private agent → exposure notice + required confirm checkbox", func(t *testing.T) {
		reg := agentDetailReg(`{"agent_id":"a1","name":"Bot","owner_username":"alice"}`)
		// agentDetailReg already returns an empty ACL set → private.
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "id": "a1"}))
		body := rec.Body.String()
		if !strings.Contains(body, "This agent is private") {
			t.Error("expected the private-exposure notice on the Promote form")
		}
		if !strings.Contains(body, `name="confirm_expose"`) {
			t.Error("expected the required confirm_expose checkbox for a private agent")
		}
	})

	t.Run("shared agent (open ACL) → no confirm checkbox", func(t *testing.T) {
		reg := agentDetailReg(`{"agent_id":"a1","name":"Bot","owner_username":"alice"}`)
		reg.on(http.MethodGet, "/v1/agents/a1/acls", http.StatusOK,
			`{"acls":[{"subject":"open","level":"full"}]}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "id": "a1"}))
		body := rec.Body.String()
		if strings.Contains(body, `name="confirm_expose"`) {
			t.Error("a shared agent should not show the exposure confirmation")
		}
		if strings.Contains(body, "This agent is private") {
			t.Error("a shared agent should not show the private notice")
		}
	})
}

func TestHandleAgentRuntimePut(t *testing.T) {
	idPath := map[string]string{"slug": "acme", "id": "a1"}

	t.Run("set URL → 303 redirect + registry PUT carries the URL", func(t *testing.T) {
		reg := newFake() // default 200 {}
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentRuntimePut(rec, ctxReq(http.MethodPost, "/x", "runtime_url=https://r.example/x", idPath))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code=%d, want 303", rec.Code)
		}
		last := reg.lastTo(http.MethodPut, "/v1/agents/a1/runtime")
		if last == nil {
			t.Fatal("expected a registry PUT to the runtime endpoint")
		}
		if !strings.Contains(string(last.body), "https://r.example/x") {
			t.Errorf("PUT body = %s, want the runtime URL", last.body)
		}
	})

	t.Run("clear URL → 303 redirect + empty runtime_url", func(t *testing.T) {
		reg := newFake()
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentRuntimePut(rec, ctxReq(http.MethodPost, "/x", "runtime_url=", idPath))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code=%d, want 303", rec.Code)
		}
		if last := reg.lastTo(http.MethodPut, "/v1/agents/a1/runtime"); last == nil ||
			!strings.Contains(string(last.body), `"runtime_url":""`) {
			t.Errorf("expected an empty runtime_url in the PUT body, got %v", last)
		}
	})

	t.Run("registry rejects → status + reason surfaced", func(t *testing.T) {
		reg := newFake()
		reg.on(http.MethodPut, "/v1/agents/a1/runtime", http.StatusBadRequest,
			`{"reason":"runtime_url must be an http(s) URL"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentRuntimePut(rec, ctxReq(http.MethodPost, "/x", "runtime_url=nope", idPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code=%d, want 400", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "http(s) URL") {
			t.Errorf("body = %q, want the registry reason", rec.Body.String())
		}
	})
}

func TestHandleAgentSystemPromptPatch(t *testing.T) {
	idPath := map[string]string{"slug": "acme", "id": "a1"}

	t.Run("save prompt → 303 redirect, PATCH carries system_prompt", func(t *testing.T) {
		reg := newFake() // default 200 {}
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentSystemPromptPatch(rec, ctxReq(http.MethodPost, "/x", "system_prompt=You+are+a+helper.", idPath))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code=%d, want 303", rec.Code)
		}
		last := reg.lastTo(http.MethodPatch, "/v1/agents/a1")
		if last == nil {
			t.Fatal("expected a registry PATCH to the agent endpoint")
		}
		if !strings.Contains(string(last.body), "You are a helper.") {
			t.Errorf("PATCH body = %s, want the system_prompt", last.body)
		}
	})

	t.Run("registry error → 502", func(t *testing.T) {
		reg := newFake()
		reg.onErr(http.MethodPatch, "/v1/agents/a1", errors.New("connection refused"))
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentSystemPromptPatch(rec, ctxReq(http.MethodPost, "/x", "system_prompt=hi", idPath))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("code=%d, want 502", rec.Code)
		}
	})

	t.Run("registry rejects → status + reason surfaced", func(t *testing.T) {
		reg := newFake()
		reg.on(http.MethodPatch, "/v1/agents/a1", http.StatusForbidden, `{"reason":"not the owner"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentSystemPromptPatch(rec, ctxReq(http.MethodPost, "/x", "system_prompt=hi", idPath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("code=%d, want 403", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "not the owner") {
			t.Errorf("body = %q, want the registry reason", rec.Body.String())
		}
	})
}

// TestHandleAgentDetail_RetiredModelBadge covers the ADR-0149 raw-text pin
// enrichment: an agent pinned to a retired model still shows the model (never
// breaks/blanks) plus a "Retired — replaced by X" badge, resolved via the
// vendor+model lookup rather than the raw preferred_model string.
func TestHandleAgentDetail_RetiredModelBadge(t *testing.T) {
	reg := agentDetailReg(`{"agent_id":"a1","name":"Bot","owner_username":"bob","preferred_vendor":"anthropic","preferred_model":"claude-sonnet-4-5"}`)
	gw := newFake().on(http.MethodGet, "/v1/llm/models/lookup", http.StatusOK,
		`{"found":true,"model":{"display_name":"Claude Sonnet 4.5","retired":true,"replacement_display_name":"Claude Sonnet 4.6"}}`)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "id": "a1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"Claude Sonnet 4.5", "Retired", "replaced by Claude Sonnet 4.6"} {
		if !strings.Contains(body, want) {
			t.Errorf("agent detail missing %q, body=%s", want, body)
		}
	}
}

// TestHandleAgentDetail_UnknownPreferredModelDegradesGracefully covers the
// lookup-miss path: a preferred_model with no catalogue match still renders
// the raw string, no badge, no error — preferred_model is free text, not FK'd.
func TestHandleAgentDetail_UnknownPreferredModelDegradesGracefully(t *testing.T) {
	reg := agentDetailReg(`{"agent_id":"a1","name":"Bot","owner_username":"bob","preferred_vendor":"anthropic","preferred_model":"some-legacy-model"}`)
	gw := newFake().on(http.MethodGet, "/v1/llm/models/lookup", http.StatusOK, `{"found":false}`)
	s := newTestServer(t, reg, gw, nil)

	rec := httptest.NewRecorder()
	s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "id": "a1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "some-legacy-model") {
		t.Error("raw preferred_model should still render on a lookup miss")
	}
	if strings.Contains(body, ">Retired<") {
		t.Error("no retired badge expected for an unresolved model")
	}
}
