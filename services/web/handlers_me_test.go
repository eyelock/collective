package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// /me is the tabbed self view: Profile (display name + bio, the agents you run
// BY NAME, your public presence) plus Activity / Recognition / "Looking for"
// tabs. Assert the tab scaffold is present exactly once, the Profile content
// renders by name, and no self-collaboration section or raw UUID leaks.
func TestHandleMe_rendersTabsAndProfileByName(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/partners/alice/profile", http.StatusOK,
		`{"display_name":"Alice Smith","bio":"I run onboarding agents."}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK,
		`{"agents":[{"agent_id":"ag-1","name":"onboarding-guide","description":"Greets newcomers"}]}`)
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK,
		`[{"agent_id":"ag-1","name":"onboarding-guide","owner_username":"alice"},{"agent_id":"ag-2","name":"NotMine","owner_username":"bob"}]`)

	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleMe(rec, ctxReq(http.MethodGet, "/me", "", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	body := rec.Body.String()

	for _, want := range []string{"Alice Smith", "I run onboarding agents.", "onboarding-guide", "Your agents", "Your presence"} {
		if !strings.Contains(body, want) {
			t.Errorf("/me missing %q", want)
		}
	}

	// Exactly one Basecoat tab group (one role="tablist"), with the expected panels.
	if n := strings.Count(body, `role="tablist"`); n != 1 {
		t.Errorf("/me should have exactly one tablist group, found %d", n)
	}
	for _, panel := range []string{`id="profile"`, `id="activity"`, `id="costs"`, `id="recognition"`, `id="looking-for"`} {
		if !strings.Contains(body, panel) {
			t.Errorf("/me missing tab panel %s", panel)
		}
	}
	for _, tab := range []string{`aria-controls="profile"`, `aria-controls="activity"`, `aria-controls="costs"`, `aria-controls="recognition"`, `aria-controls="looking-for"`} {
		if !strings.Contains(body, tab) {
			t.Errorf("/me missing tab %s", tab)
		}
	}

	// Presence is scoped to my own published agents — bob's agent must not show.
	if strings.Contains(body, "NotMine") {
		t.Errorf("/me leaked another owner's agent")
	}
	// It is an identity page, NOT a work stream / self-collaboration.
	if strings.Contains(strings.ToLower(body), "between you & you") {
		t.Errorf("/me must not render a self-collaboration section")
	}
	// No raw UUID rendered.
	if strings.Contains(body, "ag-1") || strings.Contains(body, "ag-2") {
		t.Errorf("/me leaked a raw agent id")
	}
}

// ADR-0094 §3: a collective-owned agent has no workspace home and no
// owner_username, so it drops from BOTH /me surfaces "for free" — "Your agents"
// is workspace-scoped (the collective agent isn't in alice's workspace list),
// and "Your presence" filters by owner_username == me (the collective agent's
// is empty). No new filter is needed; this test pins that behaviour so a
// regression (e.g. a collective agent leaking onto a personal surface) fails.
func TestHandleMe_collectiveAgentsDropFromPersonalSurfaces(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/partners/alice/profile", http.StatusOK,
		`{"display_name":"Alice Smith","bio":"."}`)
	// Workspace agents — only alice's own agent (the collective agent has no
	// workspace, so the registry never returns it here).
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK,
		`{"agents":[{"agent_id":"ag-1","name":"alice-helper","description":"Mine"}]}`)
	// Collective-wide listing carries a collective agent (owner_scope collective,
	// empty owner_username) alongside alice's published agent.
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK,
		`[{"agent_id":"ag-1","name":"alice-helper","owner_username":"alice","owner_scope":"partner"},{"agent_id":"ag-9","name":"zzz-collective-fixture","owner_username":"","owner_scope":"collective"}]`)

	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleMe(rec, ctxReq(http.MethodGet, "/me", "", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "alice-helper") {
		t.Errorf("/me should still show alice's own agent")
	}
	// The collective agent must appear on NEITHER personal surface.
	if strings.Contains(body, "zzz-collective-fixture") {
		t.Errorf("/me leaked a collective-owned agent onto a personal surface")
	}
}

// The Activity tab on /me renders the caller's usage rollup BY NAME — the meter
// rows carry agent_name, which the table shows directly; no raw agent_id may
// leak into the rendered table.
func TestHandleMe_activityTabNamesNotUUIDs(t *testing.T) {
	meter := newFake()
	// /v1/usage (caller-scoped) and /v1/errors/recent both fall through to def.
	meter.on(http.MethodGet, "/v1/usage", http.StatusOK,
		`{"results":[{"period_day":"2026-06-01","agent_name":"onboarding-guide","status":"ok","interaction_count":3}]}`)
	meter.on(http.MethodGet, "/v1/errors/recent", http.StatusOK, `{"results":[]}`)

	s := newTestServer(t, nil, nil, meter)
	rec := httptest.NewRecorder()
	s.handleMe(rec, ctxReq(http.MethodGet, "/me", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Usage rollup") || !strings.Contains(body, "onboarding-guide") {
		t.Errorf("/me Activity tab missing usage rollup by name")
	}
}

// The Costs tab on /me renders the caller's OWN spend (interaction count +
// cost), read from their own row in the meter distribution split.
func TestHandleMe_costsTabOwnSpend(t *testing.T) {
	// distMineJSON's own row (tPartner) → 4 interactions, 0.04 cost.
	meter := newFake().on(http.MethodGet, "/v1/usage/distribution", http.StatusOK, distMineJSON)
	s := newTestServer(t, nil, nil, meter)
	rec := httptest.NewRecorder()
	s.handleMe(rec, ctxReq(http.MethodGet, "/me", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `id="costs"`) {
		t.Error("/me missing the Costs tab panel")
	}
	if !strings.Contains(body, "Your interactions") || !strings.Contains(body, "0.04") {
		t.Error("/me Costs tab missing the caller's own spend figure")
	}
}

// The "Looking for" tab renders the caller's recurring unmet searches (FR25).
func TestHandleMe_lookingForTab(t *testing.T) {
	gw := newFake()
	gw.on(http.MethodGet, "/v1/suggestions", http.StatusOK,
		`{"suggestions":[{"prompt":"a tax-filing helper","occurrences":4,"last_seen":"2026-06-01","matching_agents":[]}]}`)

	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleMe(rec, ctxReq(http.MethodGet, "/me", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "a tax-filing helper") || !strings.Contains(body, "Build an agent for this") {
		t.Errorf("/me \"Looking for\" tab missing suggestion prompt")
	}
}

// Every /me source is best-effort: a failed profile read degrades to a Note and
// still renders 200.
func TestHandleMe_degradesGracefully(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/partners/alice/profile", http.StatusInternalServerError, `{}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[]}`)
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK, `{"results":[]}`)

	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleMe(rec, ctxReq(http.MethodGet, "/me", "", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "profile is unavailable") {
		t.Errorf("expected a degradation note for the failed profile read")
	}
}
