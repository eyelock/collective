// handlers_template_agents_test.go — web tests for ADR-0095: template badges
// + the seed-to-partner affordance on the admin console, the admin
// collective-agent detail page (the ADR-0094 §4 management surface), the hide
// affordance on a partner's copy, and the hidden/template filters on every
// discovery surface (/me, Discover, Directory).
package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

const templateAgentsJSON = `[
	{"agent_id":"t1","name":"tell-me-a-joke","owner_scope":"collective","is_template":true,"classification":"assistant","description":"the demo"},
	{"agent_id":"c9","name":"zzz-collective-fixture","owner_scope":"collective","classification":"assistant"},
	{"agent_id":"a1","name":"alice-copy","owner_username":"alice","owner_scope":"partner","classification":"assistant"},
	{"agent_id":"a2","name":"hidden-copy","owner_username":"alice","owner_scope":"partner","classification":"assistant","hidden_at":"2026-06-07T10:00:00Z"}
]`

// --- admin console: badge + seed affordance ----------------------------------

func TestHandleAdmin_templateBadgeAndSeedForm(t *testing.T) {
	reg := newFake().
		on(http.MethodGet, "/v1/admin/members", http.StatusOK, adminMembersJSON).
		on(http.MethodGet, "/v1/agents", http.StatusOK, templateAgentsJSON)
	s := newTestServer(t, reg, nil, nil)

	sess := testSession()
	sess.IsCollectiveAdmin = true
	rec := httptest.NewRecorder()
	s.handleAdmin(rec, ctxReqSession(http.MethodGet, "/admin", "", sess))
	body := rec.Body.String()
	for _, want := range []string{
		"<mark>template</mark>",       // the template badge on the collective sub-tab
		`action="/admin/agents/seed"`, // the seed-to-partner form (admin hint)
		`href="/admin/agents/t1"`,     // templates get the same Edit affordance
		"Editing a template changes what FUTURE partners receive",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("admin console missing %q", want)
		}
	}

	// Non-admin: no seed form, no Edit links (display hint off).
	recN := httptest.NewRecorder()
	s.handleAdmin(recN, ctxReq(http.MethodGet, "/admin", "", nil))
	bodyN := recN.Body.String()
	if strings.Contains(bodyN, `action="/admin/agents/seed"`) {
		t.Error("non-admin must not see the seed-templates form")
	}
}

func TestHandleAdminSeedTemplates_redirects(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		body      string
		wantInLoc string
	}{
		{"seeded", http.StatusOK, `{"status":"ok","seeded":["tell-me-a-joke"],"skipped":[]}`, "ok=templates_seeded&u=noor"},
		{"all skipped", http.StatusOK, `{"status":"ok","seeded":[],"skipped":["tell-me-a-joke"]}`, "ok=templates_skipped&u=noor"},
		{"forbidden", http.StatusForbidden, `{"status":"denied"}`, "err=seed_forbidden"},
		{"no workspace", http.StatusConflict, `{"status":"error"}`, "err=seed_noworkspace"},
		{"failed", http.StatusInternalServerError, `{"status":"error"}`, "err=seed_failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := newFake().on(http.MethodPost, "/v1/partners/noor/seed-templates", tc.status, tc.body)
			s := newTestServer(t, reg, nil, nil)
			rec := httptest.NewRecorder()
			s.handleAdminSeedTemplates(rec, ctxReq(http.MethodPost, "/admin/agents/seed", "username=noor", nil))
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("code = %d, want 303", rec.Code)
			}
			if loc := rec.Header().Get("Location"); !strings.Contains(loc, tc.wantInLoc) {
				t.Errorf("Location = %q, want it to contain %q", loc, tc.wantInLoc)
			}
		})
	}
}

// --- admin collective-agent detail page (ADR-0094 §4) -------------------------

func adminAgentReg() *fakeCaller {
	return newFake().
		on(http.MethodGet, "/v1/agents/t1", http.StatusOK,
			`{"agent_id":"t1","name":"tell-me-a-joke","owner_scope":"collective","is_template":true,"classification":"assistant","description":"the demo","system_prompt":"You tell jokes.","response_field":"joke","runtime_url":""}`).
		on(http.MethodGet, "/v1/agents/t1/acls", http.StatusOK, `{"acls":[{"subject":"open","level":"full"}]}`).
		on(http.MethodGet, "/v1/agents/t1/acls/effective", http.StatusOK, `{"effective":[]}`).
		on(http.MethodGet, "/v1/agents/t1/acls/history", http.StatusOK, `{"history":[]}`)
}

// adminAgentReq builds the GET /admin/agents/{id} request for a given session.
func adminAgentReq(sess *session, id string) *http.Request {
	r := ctxReqSession(http.MethodGet, "/admin/agents/"+id, "", sess)
	r.SetPathValue("id", id)
	return r
}

func TestHandleAdminAgentDetail_rendersForAdmin(t *testing.T) {
	s := newTestServer(t, adminAgentReg(), nil, nil)
	sess := testSession()
	sess.IsCollectiveAdmin = true
	rec := httptest.NewRecorder()
	s.handleAdminAgentDetail(rec, adminAgentReq(sess, "t1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"tell-me-a-joke",
		"<mark>template</mark>",
		"future</strong> partners", // the template "future copies only" note
		`action="/admin/agents/t1/description"`,
		`action="/admin/agents/t1/system_prompt"`,
		`action="/admin/agents/t1/runtime"`,
		`action="/admin/agents/t1/withdraw"`,
		"Current ACLs", // the shared ACL panel renders
		`hx-put="/admin/agents/t1/acls"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("admin agent page missing %q", want)
		}
	}
}

func TestHandleAdminAgentDetail_nonAdminReadsOnly(t *testing.T) {
	// The forms render behind the IsCollectiveAdmin DISPLAY HINT (ADR-0091) —
	// a non-admin gets the read-only view; the registry would 403 writes anyway.
	s := newTestServer(t, adminAgentReg(), nil, nil)
	rec := httptest.NewRecorder()
	s.handleAdminAgentDetail(rec, adminAgentReq(testSession(), "t1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, `action="/admin/agents/t1/description"`) {
		t.Error("non-admin must not see the edit affordances")
	}
	if !strings.Contains(body, "Current ACLs") {
		t.Error("non-admin should still see the read-only ACL panel")
	}
}

func TestHandleAdminAgentDetail_partnerAgent404s(t *testing.T) {
	// A partner-owned agent has its owner's workspace page — this route serves
	// collective agents only (and the workspace route 404s collective agents,
	// the mirror guard, covered in TestHandleAgentDetail).
	reg := newFake().on(http.MethodGet, "/v1/agents/a1", http.StatusOK,
		`{"agent_id":"a1","name":"alice-copy","owner_scope":"partner","owner_username":"alice"}`)
	s := newTestServer(t, reg, nil, nil)
	sess := testSession()
	sess.IsCollectiveAdmin = true
	rec := httptest.NewRecorder()
	s.handleAdminAgentDetail(rec, adminAgentReq(sess, "a1"))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404 for a partner-owned agent", rec.Code)
	}
}

func TestHandleAdminAgentDetail_missingAgent404s(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/agents/zz", http.StatusNotFound, `{"status":"error"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleAdminAgentDetail(rec, adminAgentReq(testSession(), "zz"))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404", rec.Code)
	}
}

func TestHandleAdminAgentDescription_patchesAndRedirects(t *testing.T) {
	reg := newFake().on(http.MethodPatch, "/v1/agents/t1", http.StatusOK, `{"status":"ok"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/admin/agents/t1/description", "description=fresher+demo", map[string]string{"id": "t1"})
	s.handleAdminAgentDescription(rec, r)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code = %d, want 303 (body %s)", rec.Code, rec.Body.String())
	}
	last := reg.lastTo(http.MethodPatch, "/v1/agents/t1")
	if last == nil || !strings.Contains(string(last.body), `"description":"fresher demo"`) {
		t.Errorf("PATCH body = %v, want description field", last)
	}
	if loc := rec.Header().Get("Location"); loc != "/admin/agents/t1" {
		t.Errorf("Location = %q", loc)
	}
}

func TestHandleAdminAgentActions_forwardAndRedirect(t *testing.T) {
	t.Run("system prompt PATCHes and returns to the page", func(t *testing.T) {
		reg := newFake().on(http.MethodPatch, "/v1/agents/t1", http.StatusOK, `{"status":"ok"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdminAgentSystemPrompt(rec, ctxReq(http.MethodPost, "/x", "system_prompt=be+funnier", map[string]string{"id": "t1"}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303 (body %s)", rec.Code, rec.Body.String())
		}
		last := reg.lastTo(http.MethodPatch, "/v1/agents/t1")
		if last == nil || !strings.Contains(string(last.body), `"system_prompt":"be funnier"`) {
			t.Errorf("PATCH body = %v", last)
		}
	})
	t.Run("a registry 403 flows through, not a silent success", func(t *testing.T) {
		reg := newFake().on(http.MethodPatch, "/v1/agents/t1", http.StatusForbidden, `{"reason":"agent:manage_collective required"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdminAgentSystemPrompt(rec, ctxReq(http.MethodPost, "/x", "system_prompt=hax", map[string]string{"id": "t1"}))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("code = %d, want the registry's 403 (ADR-0091: registry decides)", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "agent:manage_collective required") {
			t.Errorf("registry reason should surface: %s", rec.Body.String())
		}
	})
	t.Run("runtime PUTs and redirects", func(t *testing.T) {
		reg := newFake().on(http.MethodPut, "/v1/agents/t1/runtime", http.StatusOK, `{"status":"ok"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdminAgentRuntime(rec, ctxReq(http.MethodPost, "/x", "runtime_url=https://r.example", map[string]string{"id": "t1"}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303", rec.Code)
		}
		if reg.lastTo(http.MethodPut, "/v1/agents/t1/runtime") == nil {
			t.Error("runtime change not forwarded")
		}
	})
	t.Run("withdraw POSTs and returns to the console", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/agents/t1/withdraw", http.StatusOK, `{"status":"ok"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdminAgentWithdraw(rec, ctxReq(http.MethodPost, "/x", "", map[string]string{"id": "t1"}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303", rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "/admin#agents-collective" {
			t.Errorf("Location = %q, want /admin#agents-collective (the agent left /v1/agents)", loc)
		}
	})
	t.Run("withdraw refusal flows through", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/agents/t1/withdraw", http.StatusForbidden, `{"reason":"nope"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdminAgentWithdraw(rec, ctxReq(http.MethodPost, "/x", "", map[string]string{"id": "t1"}))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("code = %d, want 403", rec.Code)
		}
	})
}

func TestHandleAdminSeedTemplates_edges(t *testing.T) {
	t.Run("empty username redirects with seed_failed", func(t *testing.T) {
		s := newTestServer(t, newFake(), nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdminSeedTemplates(rec, ctxReq(http.MethodPost, "/admin/agents/seed", "username=", nil))
		if loc := rec.Header().Get("Location"); !strings.Contains(loc, "err=seed_failed") {
			t.Errorf("Location = %q", loc)
		}
	})
	t.Run("unreachable registry redirects with seed_unreachable", func(t *testing.T) {
		reg := newFake().onErr(http.MethodPost, "/v1/partners/noor/seed-templates", errors.New("connection refused"))
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdminSeedTemplates(rec, ctxReq(http.MethodPost, "/admin/agents/seed", "username=noor", nil))
		if loc := rec.Header().Get("Location"); !strings.Contains(loc, "err=seed_unreachable") {
			t.Errorf("Location = %q", loc)
		}
	})
}

// adminFlash narrates the seed PRG codes (and refusals) on the console.
func TestAdminFlash_templateSeedCodes(t *testing.T) {
	cases := []struct {
		query  string
		flash  string
		errMsg string
	}{
		{"ok=templates_seeded&u=noor", "Templates seeded to noor.", ""},
		{"ok=templates_skipped&u=noor", "Nothing to seed — noor already holds every template.", ""},
		{"err=seed_forbidden", "", "Seeding templates needs the Collective Admin role."},
		{"err=seed_noworkspace", "", "That member has no workspace to seed into — associates get one at nomination."},
		{"err=seed_unreachable", "", "Registry unreachable — the templates weren't seeded."},
		{"err=seed_failed", "", "The template seed failed. Try again."},
	}
	for _, tc := range cases {
		q, _ := url.ParseQuery(tc.query)
		flash, errMsg := adminFlash(q)
		if flash != tc.flash || errMsg != tc.errMsg {
			t.Errorf("adminFlash(%q) = (%q, %q), want (%q, %q)", tc.query, flash, errMsg, tc.flash, tc.errMsg)
		}
	}
}

// --- hide affordance on the partner's copy ------------------------------------

func TestHandleHideUnhideAgent_forwardsAndRedirects(t *testing.T) {
	reg := newFake().
		on(http.MethodPost, "/v1/agents/a2/hide", http.StatusOK, `{"status":"ok","hidden":true}`).
		on(http.MethodPost, "/v1/agents/a2/unhide", http.StatusOK, `{"status":"ok","hidden":false}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleHideAgent(rec, ctxReq(http.MethodPost, "/x", "", map[string]string{"id": "a2"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("hide code = %d, want 303", rec.Code)
	}
	if reg.lastTo(http.MethodPost, "/v1/agents/a2/hide") == nil {
		t.Error("hide not forwarded to the registry")
	}

	rec2 := httptest.NewRecorder()
	s.handleUnhideAgent(rec2, ctxReq(http.MethodPost, "/x", "", map[string]string{"id": "a2"}))
	if reg.lastTo(http.MethodPost, "/v1/agents/a2/unhide") == nil {
		t.Error("unhide not forwarded to the registry")
	}
}

func TestHandleHideAgent_refusalsFlowThrough(t *testing.T) {
	t.Run("registry 400 (a collective agent) surfaces its reason", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/agents/t1/hide", http.StatusBadRequest,
			`{"reason":"only partner-owned agents can be hidden"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleHideAgent(rec, ctxReq(http.MethodPost, "/x", "", map[string]string{"id": "t1"}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code = %d, want 400", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "only partner-owned agents") {
			t.Errorf("registry reason should surface: %s", rec.Body.String())
		}
	})
	t.Run("unreachable registry is a 502, not a fake success", func(t *testing.T) {
		reg := newFake().onErr(http.MethodPost, "/v1/agents/a2/hide", errors.New("connection refused"))
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleHideAgent(rec, ctxReq(http.MethodPost, "/x", "", map[string]string{"id": "a2"}))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("code = %d, want 502", rec.Code)
		}
	})
}

func TestHandleAgentDetail_hideAffordanceAndHiddenBadge(t *testing.T) {
	// Owner viewing their VISIBLE copy → the Hide affordance renders.
	reg := newFake().on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK,
		`{"agents":[{"agent_id":"a1","name":"alice-copy","owner_username":"alice"}]}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "alice", "id": "a1"}))
	body := rec.Body.String()
	if !strings.Contains(body, `action="/workspace/agents/a1/hide"`) {
		t.Error("owner should see the Hide affordance on a visible agent")
	}

	// Owner viewing their HIDDEN copy → badge + Unhide affordance; the page
	// stays fully usable (hide ≠ delete, the keep-CRUD rule).
	regH := newFake().on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK,
		`{"agents":[{"agent_id":"a2","name":"hidden-copy","owner_username":"alice","hidden_at":"2026-06-07T10:00:00Z"}]}`)
	sH := newTestServer(t, regH, nil, nil)
	recH := httptest.NewRecorder()
	sH.handleAgentDetail(recH, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "alice", "id": "a2"}))
	bodyH := recH.Body.String()
	for _, want := range []string{"HIDDEN", `action="/workspace/agents/a2/unhide"`, "System prompt"} {
		if !strings.Contains(bodyH, want) {
			t.Errorf("hidden agent page missing %q", want)
		}
	}
}

func TestHandleAgentsList_hiddenBadge(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK,
		`{"agents":[{"agent_id":"a2","name":"hidden-copy","hidden_at":"2026-06-07T10:00:00Z"}]}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleAgentsList(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "alice"}))
	if !strings.Contains(rec.Body.String(), ">hidden</mark>") {
		t.Error("the workspace agents list should badge a hidden copy (it stays listed — keep-CRUD)")
	}
}

// The workspace agents list and the admin agent tables share one silhouette:
// the pill-shaped NAME is the edit affordance (no separate Edit column), plus
// a Runtime column.
func TestHandleAgentsList_adminSilhouette(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK,
		`{"agents":[{"agent_id":"a1","name":"alice-copy","classification":"assistant","runtime_url":""}]}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleAgentsList(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "alice"}))
	body := rec.Body.String()
	for _, want := range []string{
		"<th>Runtime</th>",
		`<a href="/workspace/agents/a1"><code>alice-copy</code></a>`, // pill name = affordance
		"Local", // the runtime cell
	} {
		if !strings.Contains(body, want) {
			t.Errorf("workspace agents list missing %q", want)
		}
	}
	if strings.Contains(body, "<th>Manage</th>") {
		t.Error("no separate Manage column — the pill name is the edit affordance")
	}
}

// ADR-0095 made names non-unique: Discover collapses same-named agents into
// ONE card whose ask control picks whose agent to ask.
func TestHandleDiscover_collapsesSameNamedCopies(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/agents", http.StatusOK, `[
		{"agent_id":"j1","name":"tell-me-a-joke","owner_username":"kai","owner_scope":"partner","description":"Returns a programming joke."},
		{"agent_id":"j2","name":"tell-me-a-joke","owner_username":"sam","owner_scope":"partner","description":"Returns a programming joke."},
		{"agent_id":"j3","name":"tell-me-a-joke","owner_username":"priya","owner_scope":"partner","description":"Returns a programming joke."},
		{"agent_id":"r1","name":"florist","owner_username":"dev","owner_scope":"partner","description":"flowers"}
	]`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleDiscover(rec, ctxReq(http.MethodGet, "/discover", "", nil))
	body := rec.Body.String()

	if got := strings.Count(body, "<h3>tell-me-a-joke</h3>"); got != 1 {
		t.Errorf("same-named copies must collapse to ONE card, got %d", got)
	}
	for _, want := range []string{
		"offered by 3 members",
		`<option value="j1">by kai</option>`,
		`<option value="j2">by sam</option>`,
		`<option value="j3">by priya</option>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("collapsed card missing %q", want)
		}
	}
	// The single-offering card keeps the plain button — no picker.
	if !strings.Contains(body, `"agent_id":"r1"`) {
		t.Error("single-offering card should keep the direct ask button")
	}
	if strings.Contains(body, `<option value="r1">`) {
		t.Error("a single offering must not render a picker")
	}
}

// The partner's copy is theirs — full CRUD includes re-describing it, the
// same editor the admin page has for collective agents.
func TestHandleAgentDetail_descriptionEditorForOwner(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK,
		`{"agents":[{"agent_id":"a1","name":"alice-copy","owner_username":"alice"}]}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "alice", "id": "a1"}))
	if !strings.Contains(rec.Body.String(), `action="/workspace/agents/a1/description"`) {
		t.Error("owner should see the description editor on their copy")
	}
}

func TestHandleAgentDescriptionPatch_forwardsAndRedirects(t *testing.T) {
	reg := newFake().on(http.MethodPatch, "/v1/agents/a1", http.StatusOK, `{"status":"ok"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleAgentDescriptionPatch(rec, ctxReq(http.MethodPost, "/x", "description=my+own+joke+bot", map[string]string{"id": "a1"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code = %d, want 303", rec.Code)
	}
	last := reg.lastTo(http.MethodPatch, "/v1/agents/a1")
	if last == nil || !strings.Contains(string(last.body), `"description":"my own joke bot"`) {
		t.Errorf("PATCH body = %v", last)
	}
}

// Admin oversight rows open the agent's context page (ADR-0098) read-only —
// an admin SEES a partner's agent, never manages it (ADR-0015 gates stand).
func TestHandleAdmin_userAgentRowsLinkToContext(t *testing.T) {
	reg := newFake().
		on(http.MethodGet, "/v1/admin/members", http.StatusOK, adminMembersJSON).
		on(http.MethodGet, "/v1/agents", http.StatusOK, templateAgentsJSON)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin", "", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `href="/agents/alice/alice-copy?from=admin"`) {
		t.Error("user-agent row should open the agent context page with admin provenance")
	}
	if strings.Contains(body, `href="/admin/agents/a1"`) {
		t.Error("a partner agent must not get a management link in the admin console")
	}
}

// The drawer banner names WHOSE copy is answering ("asking tell-me-a-joke by
// noor") — ADR-0095 made names non-unique, so the name alone is ambiguous.
func TestHandleConciergeTarget_bannerNamesTheOwner(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/agents/j2", http.StatusOK,
		`{"agent_id":"j2","name":"tell-me-a-joke","owner_scope":"partner","owner_username":"noor"}`)
	s := newTestServer(t, reg, nil, nil)
	sess := testSession()
	rec := httptest.NewRecorder()
	s.handleConciergeTarget(rec, ctxReqSession(http.MethodPost, "/concierge/target",
		"agent_id=j2&name=tell-me-a-joke", sess))
	if sess.ConciergeTargetOwner != "noor" {
		t.Fatalf("ConciergeTargetOwner = %q, want noor", sess.ConciergeTargetOwner)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "tell-me-a-joke") || !strings.Contains(body, "by <strong>noor</strong>") {
		t.Errorf("drawer banner should name the owner: %s", body[:min(400, len(body))])
	}

	// Back to the front door clears the owner with the target.
	rec2 := httptest.NewRecorder()
	s.handleConciergeTarget(rec2, ctxReqSession(http.MethodPost, "/concierge/target", "agent_id=&name=", sess))
	if sess.ConciergeTargetOwner != "" {
		t.Errorf("owner should clear with the target, got %q", sess.ConciergeTargetOwner)
	}
}

// @mention retargeting skips templates and hidden copies (ADR-0095) and
// records the owner of the visible match it picks.
func TestResolveAtMention_skipsTemplatesAndHidden(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/agents", http.StatusOK, `[
		{"agent_id":"t1","name":"tell-me-a-joke","owner_scope":"collective","is_template":true},
		{"agent_id":"j9","name":"tell-me-a-joke","owner_username":"jo","owner_scope":"partner","hidden_at":"2026-06-07T10:00:00Z"},
		{"agent_id":"j2","name":"tell-me-a-joke","owner_username":"noor","owner_scope":"partner"}
	]`)
	s := newTestServer(t, reg, nil, nil)
	r := ctxReq(http.MethodPost, "/concierge/ask", "", nil)
	m := s.resolveAtMention(r, testSession(), "@tell-me-a-joke got one?")
	if m.id != "j2" || m.owner != "noor" || m.name != "tell-me-a-joke" || m.rest != "got one?" {
		t.Fatalf("resolveAtMention = %+v, want noor's visible copy (j2)", m)
	}
}

// The "admin" provenance token resolves on the context allow-list.
func TestContextOwnerFrom_adminToken(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/agents/alice/alice-copy?from=admin", nil)
	p := contextOwnerFrom(r)
	if p.Token != "admin" || p.BackHref != "/admin#agents-collective" {
		t.Fatalf("admin provenance = %+v", p)
	}
}

// --- the hidden/template filters on every discovery surface --------------------

func TestHandleMe_hiddenCopiesDropFromPersonalSurfaces(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK,
		`{"agents":[{"agent_id":"a1","name":"alice-copy"},{"agent_id":"a2","name":"hidden-copy","hidden_at":"2026-06-07T10:00:00Z"}]}`)
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK,
		`[{"agent_id":"a2","name":"hidden-copy","owner_username":"alice","owner_scope":"partner","hidden_at":"2026-06-07T10:00:00Z"}]`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleMe(rec, ctxReq(http.MethodGet, "/me", "", nil))
	body := rec.Body.String()
	if !strings.Contains(body, "alice-copy") {
		t.Error("/me should show the visible copy")
	}
	if strings.Contains(body, "hidden-copy") {
		t.Error("/me leaked a hidden copy onto a personal surface")
	}
}

func TestHandleDiscover_templatesAndHiddenDrop(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/agents", http.StatusOK, templateAgentsJSON)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleDiscover(rec, ctxReq(http.MethodGet, "/discover", "", nil))
	body := rec.Body.String()
	if strings.Contains(body, "tell-me-a-joke") {
		t.Error("a template must not be browsable on Discover (admin console only)")
	}
	if strings.Contains(body, "hidden-copy") {
		t.Error("a hidden copy must drop from Discover")
	}
	if !strings.Contains(body, "alice-copy") {
		t.Error("a visible partner copy should list on Discover")
	}
}

func TestHandleDirectory_templatesAndHiddenDrop(t *testing.T) {
	reg := newFake().
		on(http.MethodGet, "/v1/members", http.StatusOK, `[]`).
		on(http.MethodGet, "/v1/agents", http.StatusOK, templateAgentsJSON)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleDirectory(rec, ctxReq(http.MethodGet, "/directory", "", nil))
	body := rec.Body.String()
	if strings.Contains(body, "tell-me-a-joke") {
		t.Error("a template must not be an openable context in the Directory")
	}
	if strings.Contains(body, "hidden-copy") {
		t.Error("a hidden copy must drop from the Directory")
	}
	if !strings.Contains(body, "alice-copy") {
		t.Error("a visible partner copy should appear in the Directory")
	}
}
