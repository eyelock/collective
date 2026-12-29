package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

const (
	adminMembersJSON = `[{"partner_id":"p1","username":"kai","roles":["collective.admin"],"role_names":["Collective Admin"]},{"partner_id":"p2","username":"noor","roles":[],"role_names":[]}]`
	adminAgentsJSON  = `[{"agent_id":"a1","name":"Helper","owner_username":"kai","owner_scope":"partner","classification":"open","hosted":false},{"agent_id":"a2","name":"Remote","owner_username":"noor","owner_scope":"partner","classification":"restricted","hosted":true}]`
	// ADR-0094 — a mixed listing: one collective-owned agent (no owner), one
	// partner-owned, for the Agents-tab split assertions.
	adminAgentsSplitJSON = `[{"agent_id":"c9","name":"zzz-collective-fixture","owner_username":"","owner_scope":"collective","classification":"assistant","hosted":false},{"agent_id":"a1","name":"Helper","owner_username":"kai","owner_scope":"partner","classification":"assistant","hosted":false}]`
	adminChannelsJSON    = `{"routes":[{"id":"r1","username":"kai","adapter":"email","address":"kai@x.io","carrier":"c0 mailer","enabled":true,"delivered":3,"failed":1,"pending":0}]}`
	adminAuditJSON       = `{"changes":[{"agent_id":"a1","agent_name":"Helper","changed_by":"kai","reason":"tighten access","changed_at":"2026-05-26T10:00:00Z"}]}`
)

// fullAdminReg is a registry fake wired with all four admin-console reads.
func fullAdminReg() *fakeCaller {
	return newFake().
		on(http.MethodGet, "/v1/admin/members", http.StatusOK, adminMembersJSON).
		on(http.MethodGet, "/v1/agents", http.StatusOK, adminAgentsJSON).
		on(http.MethodGet, "/v1/admin/channels", http.StatusOK, adminChannelsJSON).
		on(http.MethodGet, "/v1/admin/audit", http.StatusOK, adminAuditJSON).
		on(http.MethodGet, "/v1/admin/collective/invite-ttl", http.StatusOK, `{"partner_invite_ttl_hours":72}`)
}

func TestHandleAdmin(t *testing.T) {
	t.Run("admin sees members, agents, channels, audit + a Costs link", func(t *testing.T) {
		reg := fullAdminReg()
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin", "", nil))

		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{
			"Collective admin",
			"kai", "noor", "Collective Admin", // members + role display names
			"Helper", "Remote", "Partner-hosted", "Local", // agents oversight
			"kai@x.io", "email", // channels oversight + health
			"tighten access", // audit trail
			`href="/costs"`,  // cost lives on /costs now — a link, not a rebuild
			`name="partner_invite_ttl_days" min="1" max="365" step="1" value="3"`, // 72h → 3 days
		} {
			if !strings.Contains(body, want) {
				t.Errorf("page missing %q", want)
			}
		}
		// The cost tables no longer live on the admin console — they moved to /costs.
		for _, gone := range []string{"Billing &amp; activity", "Collective activity", "Per-Partner breakdown"} {
			if strings.Contains(body, gone) {
				t.Errorf("admin console still renders retired cost element %q", gone)
			}
		}
		// JWT forwarded to the registry on the gated members call.
		if c := reg.lastTo(http.MethodGet, "/v1/admin/members"); c == nil || c.id.Bearer != "test.jwt.token" {
			t.Errorf("registry JWT not forwarded: %+v", c)
		}
	})

	t.Run("non-admin (registry 403) gets a clean 403, not the console", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/admin/members", http.StatusForbidden, `{"reason":"denied"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin", "", nil))

		if rec.Code != http.StatusForbidden {
			t.Fatalf("code = %d, want 403", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "Admins only") {
			t.Errorf("expected admin-only notice, got: %s", body)
		}
		// Must not leak the console tables to a non-admin.
		if strings.Contains(body, "tighten access") {
			t.Error("console body rendered for a non-admin")
		}
	})

	t.Run("registry unreachable → error banner, no panic", func(t *testing.T) {
		reg := newFake().onErr(http.MethodGet, "/v1/admin/members", errMeterDown)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin", "", nil))
		if !strings.Contains(rec.Body.String(), "registry unreachable") {
			t.Errorf("expected error banner, got: %s", rec.Body.String())
		}
	})

	t.Run("a soft sub-read failure → console still renders", func(t *testing.T) {
		// Channels/audit absent (fall through to the {} default) — the console
		// still renders members + agents + the Costs link.
		reg := newFake().
			on(http.MethodGet, "/v1/admin/members", http.StatusOK, adminMembersJSON).
			on(http.MethodGet, "/v1/agents", http.StatusOK, adminAgentsJSON)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin", "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "kai") {
			t.Error("members should still render")
		}
		if !strings.Contains(body, `href="/costs"`) {
			t.Error("expected the Costs link")
		}
	})
}

// The Members/Agents tab badges are sourced from each list's X-Total-Count
// header (ADR-0139 §8), not the number of rows loaded — so they stay correct
// even when the console pages rather than exhausting. Both fixtures carry 2
// rows; the totals (12, 30) prove the badge reads the header.
func TestHandleAdmin_totalCountBadges(t *testing.T) {
	t.Run("badges show the X-Total-Count total, not the loaded page size", func(t *testing.T) {
		reg := fullAdminReg().
			onTotal(http.MethodGet, "/v1/admin/members", http.StatusOK, adminMembersJSON, "12").
			onTotal(http.MethodGet, "/v1/agents", http.StatusOK, adminAgentsJSON, "30")
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin", "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, `Members <span class="badge-secondary col-count">12</span>`) {
			t.Errorf("members badge not sourced from X-Total-Count (want 12)")
		}
		if !strings.Contains(body, `Agents <span class="badge-secondary col-count">30</span>`) {
			t.Errorf("agents badge not sourced from X-Total-Count (want 30)")
		}
	})

	t.Run("no X-Total-Count header → badge falls back to the loaded count", func(t *testing.T) {
		reg := fullAdminReg() // .on(...) sets no X-Total-Count
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin", "", nil))
		body := rec.Body.String()
		if !strings.Contains(body, `Members <span class="badge-secondary col-count">2</span>`) {
			t.Errorf("members badge fallback wrong (want loaded len 2)")
		}
		if !strings.Contains(body, `Agents <span class="badge-secondary col-count">2</span>`) {
			t.Errorf("agents badge fallback wrong (want loaded len 2)")
		}
	})
}

// #598 — the members table fetches one page and surfaces a numbered pager
// (CONTRIBUTING.md's bounded/offset-list web pattern) instead of exhausting
// every page.
func TestHandleAdmin_membersPagination(t *testing.T) {
	t.Run("total > one page → Previous/page-links/Next, current page marked", func(t *testing.T) {
		reg := fullAdminReg().
			onTotal(http.MethodGet, "/v1/admin/members", http.StatusOK, adminMembersJSON, "12")
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin?limit=5&offset=5", "", nil))

		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{
			`href="/admin?limit=5&amp;offset=0"`,  // Previous + page 1
			`href="/admin?limit=5&amp;offset=10"`, // page 3 + Next
			`aria-current="page"`,                 // current page (2) marked
		} {
			if !strings.Contains(body, want) {
				t.Errorf("pager missing %q in: %s", want, body)
			}
		}
		if strings.Contains(body, "Load more members") {
			t.Error("bounded/offset list must use the numbered pager, not Load more")
		}
	})

	t.Run("total fits in one page → no pager at all", func(t *testing.T) {
		reg := fullAdminReg().
			onTotal(http.MethodGet, "/v1/admin/members", http.StatusOK, adminMembersJSON, "2")
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin", "", nil))
		body := rec.Body.String()
		if strings.Contains(body, `aria-current="page"`) || strings.Contains(body, "Load more members") {
			t.Errorf("expected no pager on a single-page list, got: %s", body)
		}
	})

	t.Run("a page-link click's offset/limit are forwarded to the registry", func(t *testing.T) {
		reg := fullAdminReg()
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin?limit=5&offset=5", "", nil))

		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200", rec.Code)
		}
		got := reg.lastTo(http.MethodGet, "/v1/admin/members")
		if got == nil || got.path != "/v1/admin/members?limit=5&offset=5" {
			t.Errorf("registry call = %+v, want cursor forwarded", got)
		}
	})
}

func TestAdminMembersCursor(t *testing.T) {
	cases := []struct {
		name string
		url  string
		want string
	}{
		{"no cursor params", "/admin", ""},
		{"offset only", "/admin?offset=10", "?offset=10"},
		{"limit only", "/admin?limit=5", "?limit=5"},
		{"both", "/admin?limit=5&offset=10", "?limit=5&offset=10"},
		{"unrelated params ignored", "/admin?invite_status=all", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := ctxReq(http.MethodGet, c.url, "", nil)
			if got := adminMembersCursor(r); got != c.want {
				t.Errorf("adminMembersCursor(%s) = %q, want %q", c.url, got, c.want)
			}
		})
	}
}

// Collective analytics is now an Admin tab (it was the standalone /analytics
// page). The per-agent table renders in the Analytics panel, by NAME (no raw
// agent_id UUID fallback).
func TestHandleAdmin_analyticsTab(t *testing.T) {
	reg := fullAdminReg()
	meter := newFake().on(http.MethodGet, "/v1/analytics/agents", http.StatusOK,
		`{"agents":[{"agent_id":"a1","agent_name":"Helper","total":10,"by_status":{"ok":8},"by_engagement":{"assistant":7},"escalations":3,"escalation_rate":0.3}]}`)
	s := newTestServer(t, reg, nil, meter)
	rec := httptest.NewRecorder()
	s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`aria-controls="analytics"`, // the tab is present
		`id="analytics"`,            // the panel is present
		"Helper",                    // by name
		"30.0%",                     // escalation rate
	} {
		if !strings.Contains(body, want) {
			t.Errorf("admin analytics tab missing %q", want)
		}
	}
	// Names not UUIDs — the raw agent_id must not appear as a row value.
	if strings.Contains(body, ">a1<") || strings.Contains(body, "<code>a1</code>") {
		t.Error("analytics row leaked the raw agent_id UUID")
	}
	// JWT forwarded to the meter on the analytics read.
	if c := meter.lastTo(http.MethodGet, "/v1/analytics/agents"); c == nil || c.id.Bearer != "test.jwt.token" {
		t.Errorf("meter JWT not forwarded: %+v", c)
	}
}

// The cost-distribution policy EDITOR lives on the admin console now (ADR-0073);
// /costs only shows the values read-only. With billing:configure (200), the
// editable form renders, posting to /admin/cost-policy.
func TestHandleAdmin_costPolicyEditor(t *testing.T) {
	reg := fullAdminReg().on(http.MethodGet, "/v1/billing/policy", http.StatusOK, policyJSON)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`aria-controls="cost-policy"`,      // tab present
		`id="cost-policy"`,                 // panel present
		"Save policy",                      // editable form
		`action="/admin/cost-policy"`,      // posts to the admin route
		"usage_proportional",               // current method
		`name="markup_multiplier"`,         // platform-key markup control (ADR-0118)
		`name="collective_key_markup"`,     // collective-key markup control
		`name="partner_key_markup"`,        // partner BYOK markup control
		`name="concierge_cost_allocation"`, // concierge dial control
	} {
		if !strings.Contains(body, want) {
			t.Errorf("admin Cost-policy editor missing %q", want)
		}
	}
	// "Last changed by" must resolve to a name (or a generic label) — never the
	// raw partner UUID from updated_by.
	if strings.Contains(body, "00000000-0000-0000-0000-000000000001") {
		t.Error("Cost-policy editor leaked the raw updated_by UUID")
	}
}

// A registry 403 on the policy read collapses the editor to a read-only note
// (no Save form) — the admin can see what it is but not change it.
func TestHandleAdmin_costPolicyForbidden_readOnly(t *testing.T) {
	reg := fullAdminReg().on(http.MethodGet, "/v1/billing/policy", http.StatusForbidden, `{"reason":"denied"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin", "", nil))
	body := rec.Body.String()
	if strings.Contains(body, "Save policy") {
		t.Error("policy form must not render when registry 403s")
	}
	if !strings.Contains(body, "billing:configure") {
		t.Error("expected the read-only policy note mentioning billing:configure")
	}
}

// ADR-0094 — splitAgentsByScope partitions the /v1/agents listing by owner_scope.
func TestSplitAgentsByScope(t *testing.T) {
	agents := []map[string]any{
		{"name": "concierge", "owner_scope": "collective"},
		{"name": "Helper", "owner_scope": "partner"},
		{"name": "Legacy"}, // missing scope → treated as a user agent
	}
	coll, user := splitAgentsByScope(agents)
	if len(coll) != 1 || coll[0]["name"] != "concierge" {
		t.Errorf("collective set = %v, want [concierge]", coll)
	}
	if len(user) != 2 {
		t.Errorf("user set = %v, want 2 (Helper, Legacy)", user)
	}
}

// ADR-0094 §4 — the Agents tab splits into "Collective agents" / "User agents"
// sub-tabs, fed by owner_scope. The collective agent renders under its sub-tab;
// the partner agent under User agents. An admin sees the management affordance
// (display hint only — the registry enforces).
func TestHandleAdmin_agentsSubTabsByScope(t *testing.T) {
	reg := newFake().
		on(http.MethodGet, "/v1/admin/members", http.StatusOK, adminMembersJSON).
		on(http.MethodGet, "/v1/agents", http.StatusOK, adminAgentsSplitJSON)
	s := newTestServer(t, reg, nil, nil)

	// Admin: both sub-tabs + the per-collective-agent Edit affordance.
	sess := testSession()
	sess.IsCollectiveAdmin = true
	rec := httptest.NewRecorder()
	s.handleAdmin(rec, ctxReqSession(http.MethodGet, "/admin", "", sess))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Collective agents", "User agents", // both sub-tab labels
		`aria-controls="agents-collective"`, `aria-controls="agents-user"`,
		"zzz-collective-fixture", "Helper", // each agent rendered
		`href="/admin/agents/c9"`, // collective-agent management affordance (admin hint)
	} {
		if !strings.Contains(body, want) {
			t.Errorf("admin Agents tab missing %q", want)
		}
	}

	// Non-admin: the sub-tabs still render (oversight), but no management
	// affordance for collective agents (the display hint is off).
	recN := httptest.NewRecorder()
	s.handleAdmin(recN, ctxReq(http.MethodGet, "/admin", "", nil))
	bodyN := recN.Body.String()
	if !strings.Contains(bodyN, "Collective agents") || !strings.Contains(bodyN, "User agents") {
		t.Errorf("non-admin should still see the oversight sub-tabs")
	}
	if strings.Contains(bodyN, `href="/admin/agents/c9"`) {
		t.Errorf("non-admin must not see the collective-agent management affordance")
	}
}

func TestHandleAdminMembersRender(t *testing.T) {
	// kai is already an admin → "Remove admin"; noor is not → "Make admin".
	reg := newFake().
		on(http.MethodGet, "/v1/admin/members", http.StatusOK, adminMembersJSON).
		on(http.MethodGet, "/v1/agents", http.StatusOK, adminAgentsJSON)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin", "", nil))
	body := rec.Body.String()
	for _, want := range []string{"Make admin", "Remove admin", "/admin/members/p2/grant", "/admin/members/p1/revoke"} {
		if !strings.Contains(body, want) {
			t.Errorf("members table missing %q", want)
		}
	}
}

func TestHandleAdminGrant(t *testing.T) {
	t.Run("grant → forwards assign, redirects ok=granted", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/partners/p2/roles", http.StatusOK, `{"status":"ok"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdminGrant(rec, ctxReq(http.MethodPost, "/admin/members/p2/grant", "", map[string]string{"partner_id": "p2"}))
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin?ok=granted" {
			t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
		c := reg.lastTo(http.MethodPost, "/v1/partners/p2/roles")
		if c == nil {
			t.Fatal("assign not called")
		}
		for _, want := range []string{`"role_slug":"collective.admin"`, `"scope_type":"collective"`} {
			if !strings.Contains(string(c.body), want) {
				t.Errorf("assign body missing %q: %s", want, string(c.body))
			}
		}
		if c.id.Bearer != "test.jwt.token" {
			t.Error("JWT not forwarded to registry")
		}
	})

	t.Run("registry 403 → redirect err=forbidden", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/partners/p2/roles", http.StatusForbidden, `{"reason":"denied"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdminGrant(rec, ctxReq(http.MethodPost, "/admin/members/p2/grant", "", map[string]string{"partner_id": "p2"}))
		if rec.Header().Get("Location") != "/admin?err=forbidden" {
			t.Fatalf("loc=%q", rec.Header().Get("Location"))
		}
	})
}

func TestHandleAdminRevoke(t *testing.T) {
	t.Run("revoke → forwards revoke, redirects ok=revoked", func(t *testing.T) {
		reg := newFake().on(http.MethodDelete, "/v1/partners/p1/roles/collective.admin", http.StatusOK, `{"status":"ok","removed":1}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdminRevoke(rec, ctxReq(http.MethodPost, "/admin/members/p1/revoke", "", map[string]string{"partner_id": "p1"}))
		if rec.Header().Get("Location") != "/admin?ok=revoked" {
			t.Fatalf("loc=%q", rec.Header().Get("Location"))
		}
		if reg.lastTo(http.MethodDelete, "/v1/partners/p1/roles/collective.admin") == nil {
			t.Error("revoke not called")
		}
	})

	t.Run("self-revoke is refused without calling the registry", func(t *testing.T) {
		reg := newFake().on(http.MethodDelete, "/v1/partners/"+tPartner+"/roles/collective.admin", http.StatusOK, `{"status":"ok"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		// testSession().PartnerID == tPartner
		s.handleAdminRevoke(rec, ctxReq(http.MethodPost, "/admin/members/"+tPartner+"/revoke", "", map[string]string{"partner_id": tPartner}))
		if rec.Header().Get("Location") != "/admin?err=self" {
			t.Fatalf("loc=%q, want self-guard redirect", rec.Header().Get("Location"))
		}
		if reg.lastTo(http.MethodDelete, "/v1/partners/"+tPartner+"/roles/collective.admin") != nil {
			t.Error("registry must NOT be called on a self-revoke")
		}
	})
}

func TestIsCollectiveAdmin(t *testing.T) {
	t.Run("200 → admin", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/admin/members", http.StatusOK, adminMembersJSON)
		s := newTestServer(t, reg, nil, nil)
		if !s.isCollectiveAdmin(context.Background(), testSession()) {
			t.Error("expected admin")
		}
	})
	t.Run("403 → not admin", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/admin/members", http.StatusForbidden, "{}")
		s := newTestServer(t, reg, nil, nil)
		if s.isCollectiveAdmin(context.Background(), testSession()) {
			t.Error("expected not-admin")
		}
	})
	t.Run("transport error → not admin (fails safe)", func(t *testing.T) {
		reg := newFake().onErr(http.MethodGet, "/v1/admin/members", errMeterDown)
		s := newTestServer(t, reg, nil, nil)
		if s.isCollectiveAdmin(context.Background(), testSession()) {
			t.Error("expected not-admin on transport error")
		}
	})
}

// ADR-0120 — the admin "Invite a Partner" flow posts to the collective-scoped
// endpoint (NOT the workspace card-backed one) and surfaces the one-time link.
// This is the fix for the broken card-less contractor invite.
func TestHandleAdminInvite(t *testing.T) {
	t.Run("invite → posts /v1/admin/invitations, renders the activation link (not the card-id error)", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/admin/invitations", http.StatusOK, `{"status":"ok","invitation_id":"inv1","token":"tok123"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdminInvite(rec, ctxReq(http.MethodPost, "/admin/invite", "email=new@example.com", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "/public?invite=tok123") {
			t.Errorf("expected the one-time activation link, got: %s", body)
		}
		if strings.Contains(body, "card id is required") || strings.Contains(body, "card id required") {
			t.Error("the card-id error must be gone — this lane is card-less")
		}
		// Must hit the collective endpoint, NOT the workspace invite endpoint.
		if reg.lastTo(http.MethodPost, "/v1/admin/invitations") == nil {
			t.Error("expected POST to /v1/admin/invitations")
		}
		if reg.lastTo(http.MethodPost, "/v1/workspaces/"+tUser+"/invitations") != nil {
			t.Error("must NOT post to the workspace (personal) invite endpoint")
		}
	})

	t.Run("missing email → form error, no registry call", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/admin/invitations", http.StatusOK, `{"token":"x"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdminInvite(rec, ctxReq(http.MethodPost, "/admin/invite", "", nil))
		if !strings.Contains(rec.Body.String(), "email") {
			t.Errorf("expected an email-required message, got: %s", rec.Body.String())
		}
		if reg.lastTo(http.MethodPost, "/v1/admin/invitations") != nil {
			t.Error("must not call the registry without an email")
		}
	})

	t.Run("403 → Collective Admin message, no link", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/admin/invitations", http.StatusForbidden, `{"reason":"denied"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdminInvite(rec, ctxReq(http.MethodPost, "/admin/invite", "email=new@example.com", nil))
		body := rec.Body.String()
		if !strings.Contains(body, "Collective Admin") {
			t.Errorf("expected the Collective-Admin hint, got: %s", body)
		}
		if strings.Contains(body, "/public?invite=") {
			t.Error("no activation link should render on a 403")
		}
	})
}

// ADR-0120 — revoking a pending Partner invite from the console PRGs back to the
// Members tab with a flash, forwarding to the collective revoke endpoint.
func TestHandleAdminInviteRevoke(t *testing.T) {
	t.Run("revoke → forwards, redirects ok=invite_revoked", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/admin/invitations/inv1/revoke", http.StatusOK, `{"status":"ok"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdminInviteRevoke(rec, ctxReq(http.MethodPost, "/admin/invitations/inv1/revoke", "", map[string]string{"id": "inv1"}))
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin?ok=invite_revoked#invitations" {
			t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
		if reg.lastTo(http.MethodPost, "/v1/admin/invitations/inv1/revoke") == nil {
			t.Error("revoke not forwarded")
		}
	})

	t.Run("registry 403 → err=invite_forbidden", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/admin/invitations/inv1/revoke", http.StatusForbidden, `{}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdminInviteRevoke(rec, ctxReq(http.MethodPost, "/admin/invitations/inv1/revoke", "", map[string]string{"id": "inv1"}))
		if rec.Header().Get("Location") != "/admin?err=invite_forbidden#invitations" {
			t.Fatalf("loc=%q", rec.Header().Get("Location"))
		}
	})
}

// ADR-0120 — the revoke PRG flash banners (success + the forbidden/failed/
// unreachable soft errors) render on the console after the redirect.
func TestHandleAdmin_inviteRevokeFlash(t *testing.T) {
	cases := []struct {
		query, want string
	}{
		{"ok=invite_revoked", "Partner invitation revoked."},
		{"err=invite_forbidden", "needs the Collective Admin role"},
		{"err=invite_unreachable", "Registry unreachable"},
		{"err=invite_failed", "already be used or revoked"},
	}
	for _, c := range cases {
		t.Run(c.query, func(t *testing.T) {
			s := newTestServer(t, fullAdminReg(), nil, nil)
			rec := httptest.NewRecorder()
			s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin?"+c.query, "", nil))
			if !strings.Contains(rec.Body.String(), c.want) {
				t.Errorf("flash for %q missing %q", c.query, c.want)
			}
		})
	}
}

// ADR-0120 — the admin console Members tab lists Partner invites by recipient
// email, with a status filter (default 'pending') + a per-invite revoke
// affordance. Email is the durable identifier (username is NULL until accept).
func TestHandleAdmin_partnerInvitesList(t *testing.T) {
	invites := `{"invitations":[
		{"invitation_id":"inv1","tier":"partner","status":"pending","invitee_email":"pending@example.com","expires_at":"2026-07-01T00:00:00Z","created_at":"2026-06-20T00:00:00Z"},
		{"invitation_id":"inv2","tier":"partner","status":"accepted","invitee_email":"joined@example.com","invitee_username":"newbie","expires_at":"2026-07-01T00:00:00Z","created_at":"2026-06-19T00:00:00Z"}]}`

	// Default view: filtered to 'pending' — the pending invite (with its email +
	// revoke) shows; the accepted one is filtered out.
	t.Run("default pending", func(t *testing.T) {
		reg := fullAdminReg().on(http.MethodGet, "/v1/admin/invitations", http.StatusOK, invites)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin", "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{
			"Partner invites",                            // heading (renamed from "Pending Partner invites")
			"pending@example.com",                        // recipient email column
			`<span class="badge-primary">pending</span>`, // status as a Basecoat badge (consistent set)
			"/admin/invitations/inv1/revoke",             // revoke affordance on the pending row
			"invite_status=accepted",                     // the status filter nav
			"Invite a Partner",                           // the create CTA copy
		} {
			if !strings.Contains(body, want) {
				t.Errorf("admin console missing %q", want)
			}
		}
		if strings.Contains(body, "joined@example.com") {
			t.Error("default view should filter OUT the accepted invite")
		}
	})

	// Switching to ?invite_status=accepted surfaces the accepted invite, including
	// the username it was accepted as.
	t.Run("accepted filter", func(t *testing.T) {
		reg := fullAdminReg().on(http.MethodGet, "/v1/admin/invitations", http.StatusOK, invites)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin?invite_status=accepted", "", nil))
		body := rec.Body.String()
		for _, want := range []string{"joined@example.com", "@newbie"} {
			if !strings.Contains(body, want) {
				t.Errorf("accepted view missing %q", want)
			}
		}
		if strings.Contains(body, "pending@example.com") {
			t.Error("accepted view should filter OUT the pending invite")
		}
	})
}

// TestHandleAdminMemberOffboard covers the three member lifecycle mutation
// handlers: deactivate, reactivate, and purge (ADR-0142). All use PRG.
func TestHandleAdminMemberOffboard(t *testing.T) {
	const pID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"

	t.Run("deactivate: missing reason_category → redirect err=member_deactivate_failed", func(t *testing.T) {
		gw := newFake()
		s := newTestServer(t, fullAdminReg(), gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/admin/members/"+pID+"/deactivate", "reason_note=some+note", map[string]string{"partner_id": pID})
		s.handleAdminDeactivateMember(rec, r)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "member_deactivate_failed") {
			t.Errorf("redirect location = %q, want member_deactivate_failed", loc)
		}
	})

	t.Run("deactivate: gateway 409 → redirect err=member_already_deactivated", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/admin/members/"+pID+"/deactivate", http.StatusConflict, `{}`)
		s := newTestServer(t, fullAdminReg(), gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/admin/members/"+pID+"/deactivate", "reason_category=inactivity", map[string]string{"partner_id": pID})
		s.handleAdminDeactivateMember(rec, r)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "member_already_deactivated") {
			t.Errorf("redirect location = %q, want member_already_deactivated", loc)
		}
	})

	t.Run("deactivate: login not restored → redirect err=member_login_still_disabled", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/admin/members/"+pID+"/deactivate", http.StatusBadGateway, `{"reason":"login_still_disabled"}`)
		s := newTestServer(t, fullAdminReg(), gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/admin/members/"+pID+"/deactivate", "reason_category=inactivity", map[string]string{"partner_id": pID})
		s.handleAdminDeactivateMember(rec, r)
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "member_login_still_disabled") {
			t.Errorf("redirect location = %q, want member_login_still_disabled", loc)
		}
	})

	for reason, code := range map[string]string{
		"deactivate_failed_login_disabled": "member_deactivate_login_disabled",
		"deactivate_unconfirmed":           "member_deactivate_unconfirmed",
	} {
		t.Run("deactivate: "+reason+" → redirect err="+code, func(t *testing.T) {
			gw := newFake().on(http.MethodPost, "/v1/admin/members/"+pID+"/deactivate", http.StatusBadGateway, `{"reason":"`+reason+`"}`)
			s := newTestServer(t, fullAdminReg(), gw, nil)
			rec := httptest.NewRecorder()
			r := ctxReq(http.MethodPost, "/admin/members/"+pID+"/deactivate", "reason_category=inactivity", map[string]string{"partner_id": pID})
			s.handleAdminDeactivateMember(rec, r)
			if loc := rec.Header().Get("Location"); !strings.Contains(loc, "err="+code+"#") {
				t.Errorf("redirect location = %q, want %s", loc, code)
			}
			_, msg := adminFlash(url.Values{"err": {code}})
			if !strings.Contains(msg, "login is") || strings.Contains(msg, "platform model admin") {
				t.Errorf("flash = %q, want it to say the login is disabled, not blame the admin rule", msg)
			}
		})
	}

	t.Run("deactivate: gateway 403 → redirect err=forbidden", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/admin/members/"+pID+"/deactivate", http.StatusForbidden, `{}`)
		s := newTestServer(t, fullAdminReg(), gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/admin/members/"+pID+"/deactivate", "reason_category=inactivity", map[string]string{"partner_id": pID})
		s.handleAdminDeactivateMember(rec, r)
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "err=forbidden") {
			t.Errorf("redirect location = %q, want err=forbidden", loc)
		}
	})

	t.Run("deactivate: transport error → redirect err=member_unreachable", func(t *testing.T) {
		gw := newFake().onErr(http.MethodPost, "/v1/admin/members/"+pID+"/deactivate", errMeterDown)
		s := newTestServer(t, fullAdminReg(), gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/admin/members/"+pID+"/deactivate", "reason_category=inactivity", map[string]string{"partner_id": pID})
		s.handleAdminDeactivateMember(rec, r)
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "member_unreachable") {
			t.Errorf("redirect location = %q, want member_unreachable", loc)
		}
	})

	t.Run("deactivate: happy path → redirect ok=member_deactivated", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/admin/members/"+pID+"/deactivate", http.StatusOK, `{}`)
		s := newTestServer(t, fullAdminReg(), gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/admin/members/"+pID+"/deactivate", "reason_category=inactivity&reason_note=gone+quiet", map[string]string{"partner_id": pID})
		s.handleAdminDeactivateMember(rec, r)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "member_deactivated") {
			t.Errorf("redirect location = %q, want member_deactivated", loc)
		}
	})

	t.Run("reactivate: gateway 403 → redirect err=forbidden", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/admin/members/"+pID+"/reactivate", http.StatusForbidden, `{}`)
		s := newTestServer(t, fullAdminReg(), gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/admin/members/"+pID+"/reactivate", "", map[string]string{"partner_id": pID})
		s.handleAdminReactivateMember(rec, r)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "err=forbidden") {
			t.Errorf("redirect location = %q, want err=forbidden", loc)
		}
	})

	t.Run("reactivate: transport error → redirect err=member_unreachable", func(t *testing.T) {
		gw := newFake().onErr(http.MethodPost, "/v1/admin/members/"+pID+"/reactivate", errMeterDown)
		s := newTestServer(t, fullAdminReg(), gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/admin/members/"+pID+"/reactivate", "", map[string]string{"partner_id": pID})
		s.handleAdminReactivateMember(rec, r)
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "member_unreachable") {
			t.Errorf("redirect location = %q, want member_unreachable", loc)
		}
	})

	t.Run("reactivate: gateway non-200 → redirect err=member_reactivate_failed", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/admin/members/"+pID+"/reactivate", http.StatusInternalServerError, `{}`)
		s := newTestServer(t, fullAdminReg(), gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/admin/members/"+pID+"/reactivate", "", map[string]string{"partner_id": pID})
		s.handleAdminReactivateMember(rec, r)
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "member_reactivate_failed") {
			t.Errorf("redirect location = %q, want member_reactivate_failed", loc)
		}
	})

	t.Run("reactivate: happy path → redirect ok=member_reactivated", func(t *testing.T) {
		gw := newFake().on(http.MethodPost, "/v1/admin/members/"+pID+"/reactivate", http.StatusOK, `{}`)
		s := newTestServer(t, fullAdminReg(), gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/admin/members/"+pID+"/reactivate", "", map[string]string{"partner_id": pID})
		s.handleAdminReactivateMember(rec, r)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "member_reactivated") {
			t.Errorf("redirect location = %q, want member_reactivated", loc)
		}
	})

	t.Run("purge: gateway 409 → redirect err=member_has_history", func(t *testing.T) {
		gw := newFake().on(http.MethodDelete, "/v1/admin/members/"+pID, http.StatusConflict, `{}`)
		s := newTestServer(t, fullAdminReg(), gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodDelete, "/admin/members/"+pID, "", map[string]string{"partner_id": pID})
		s.handleAdminPurgeMember(rec, r)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "member_has_history") {
			t.Errorf("redirect location = %q, want member_has_history", loc)
		}
	})

	t.Run("purge: gateway non-200 → redirect err=member_remove_failed", func(t *testing.T) {
		gw := newFake().on(http.MethodDelete, "/v1/admin/members/"+pID, http.StatusInternalServerError, `{}`)
		s := newTestServer(t, fullAdminReg(), gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodDelete, "/admin/members/"+pID, "", map[string]string{"partner_id": pID})
		s.handleAdminPurgeMember(rec, r)
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "member_remove_failed") {
			t.Errorf("redirect location = %q, want member_remove_failed", loc)
		}
	})

	t.Run("purge: transport error → redirect err=member_unreachable", func(t *testing.T) {
		gw := newFake().onErr(http.MethodDelete, "/v1/admin/members/"+pID, errMeterDown)
		s := newTestServer(t, fullAdminReg(), gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodDelete, "/admin/members/"+pID, "", map[string]string{"partner_id": pID})
		s.handleAdminPurgeMember(rec, r)
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "member_unreachable") {
			t.Errorf("redirect location = %q, want member_unreachable", loc)
		}
	})

	t.Run("purge: happy path → redirect ok=member_removed", func(t *testing.T) {
		gw := newFake().on(http.MethodDelete, "/v1/admin/members/"+pID, http.StatusOK, `{}`)
		s := newTestServer(t, fullAdminReg(), gw, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodDelete, "/admin/members/"+pID, "", map[string]string{"partner_id": pID})
		s.handleAdminPurgeMember(rec, r)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d, want 303", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "member_removed") {
			t.Errorf("redirect location = %q, want member_removed", loc)
		}
	})
}

// The legacy Integrations tab (dialog-based Test/Edit/Inbound-setup/Remove,
// ADR-0092/0093) was retired once the Spines page's Credentials tab took over
// create/edit/delete/validate for the same unified /v1/integrations resource
// — see TestSpinesWorkspace_* / TestAdminSpinesGroup_* in handlers_spines_test.go.
// Inbound setup (webhook URL, Slack manifest) is NOT ported to Credentials —
// it's a property of a spine BINDING (this Forum ↔ this Slack channel via this
// credential), not the raw credential, so it belongs on the Discuss/Tasks
// binding "Manage" screens once those are built; until then it has no UI.

// handleAdminLiveUpdatesSave PRG-redirects to the admin Live-updates tab with a
// flash reflecting the registry's status, and validates the 2-60s range before
// touching the registry (ADR-0141).
func TestHandleAdminLiveUpdatesSave(t *testing.T) {
	t.Run("valid → 303 ok, PATCH body forwarded", func(t *testing.T) {
		reg := newFake().on(http.MethodPatch, "/v1/admin/collective/live-updates", http.StatusOK, `{"status":"ok"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdminLiveUpdatesSave(rec, adminCtxReq(http.MethodPost, "/admin/live-updates", "live_poll_seconds=12", nil))
		if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "ok=live_updates_saved") {
			t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
		c := reg.lastTo(http.MethodPatch, "/v1/admin/collective/live-updates")
		if c == nil || !strings.Contains(string(c.body), `"live_poll_seconds":12`) {
			t.Errorf("PATCH body wrong: %v", c)
		}
	})

	t.Run("out of range → 303 range flash, registry never called", func(t *testing.T) {
		reg := newFake()
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdminLiveUpdatesSave(rec, adminCtxReq(http.MethodPost, "/admin/live-updates", "live_poll_seconds=120", nil))
		if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "err=live_updates_range") {
			t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
		if reg.lastTo(http.MethodPatch, "/v1/admin/collective/live-updates") != nil {
			t.Error("out-of-range value must not reach the registry")
		}
	})

	t.Run("registry 403 → forbidden flash", func(t *testing.T) {
		reg := newFake().on(http.MethodPatch, "/v1/admin/collective/live-updates", http.StatusForbidden, `{"reason":"denied"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdminLiveUpdatesSave(rec, adminCtxReq(http.MethodPost, "/admin/live-updates", "live_poll_seconds=10", nil))
		if !strings.Contains(rec.Header().Get("Location"), "err=live_updates_forbidden") {
			t.Fatalf("loc=%q", rec.Header().Get("Location"))
		}
	})
}

// handleAdminInviteTTLSave PRG-redirects to the admin Invitations tab with a
// flash reflecting the registry's status, and validates the 1-365 day range
// before touching the registry (converting days to hours on the way).
func TestHandleAdminInviteTTLSave(t *testing.T) {
	t.Run("valid → 303 ok, PATCH body forwarded in hours", func(t *testing.T) {
		reg := newFake().on(http.MethodPatch, "/v1/admin/collective/invite-ttl", http.StatusOK, `{"status":"ok"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdminInviteTTLSave(rec, adminCtxReq(http.MethodPost, "/admin/invite-ttl", "partner_invite_ttl_days=3", nil))
		if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "ok=invite_ttl_saved") {
			t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
		c := reg.lastTo(http.MethodPatch, "/v1/admin/collective/invite-ttl")
		if c == nil || !strings.Contains(string(c.body), `"partner_invite_ttl_hours":72`) {
			t.Errorf("PATCH body wrong: %v", c)
		}
	})

	t.Run("out of range → 303 range flash, registry never called", func(t *testing.T) {
		reg := newFake()
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdminInviteTTLSave(rec, adminCtxReq(http.MethodPost, "/admin/invite-ttl", "partner_invite_ttl_days=400", nil))
		if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "err=invite_ttl_range") {
			t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
		if reg.lastTo(http.MethodPatch, "/v1/admin/collective/invite-ttl") != nil {
			t.Error("out-of-range value must not reach the registry")
		}
	})

	t.Run("registry 403 → forbidden flash", func(t *testing.T) {
		reg := newFake().on(http.MethodPatch, "/v1/admin/collective/invite-ttl", http.StatusForbidden, `{"reason":"denied"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAdminInviteTTLSave(rec, adminCtxReq(http.MethodPost, "/admin/invite-ttl", "partner_invite_ttl_days=10", nil))
		if !strings.Contains(rec.Header().Get("Location"), "err=invite_ttl_forbidden") {
			t.Fatalf("loc=%q", rec.Header().Get("Location"))
		}
	})
}

const llmModelsWithRetiredJSON = `{"models":[
	{"id":"11111111-1111-1111-1111-111111111111","vendor":"anthropic","model":"claude-sonnet-4-6","display_name":"Claude Sonnet 4.6","enabled":true},
	{"id":"22222222-2222-2222-2222-222222222222","vendor":"anthropic","model":"claude-sonnet-4-5","display_name":"Claude Sonnet 4.5","enabled":true,"retired_at":"2026-06-01T00:00:00Z","retired":true,"replacement_model_id":"11111111-1111-1111-1111-111111111111","replacement_display_name":"Claude Sonnet 4.6"}
]}`

// TestHandleAdmin_ModelsTabRetiredSection covers the ADR-0149 rendering path
// for a caller who IS a platform model admin (ADR-0150): the collapsed
// "Retired models" section, its retired-at date, its "→ replacement" hint,
// the per-row Retire/Un-retire actions, and the admins-management card.
func TestHandleAdmin_ModelsTabRetiredSection(t *testing.T) {
	reg := fullAdminReg()
	gw := newFake().
		on(http.MethodGet, "/v1/llm/models", http.StatusOK, llmModelsWithRetiredJSON).
		on(http.MethodGet, "/v1/platform/model-admins", http.StatusOK, `{"admins":[{"collective_id":"id-c0","collective":"c0","partner_id":"p-kai","username":"kai","granted_at":"2026-07-02T00:00:00Z","granted_by":"operator"}]}`)
	s := newTestServer(t, reg, gw, nil)
	rec := httptest.NewRecorder()
	s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Retired models (1)",
		"Claude Sonnet 4.5",
		"→ Claude Sonnet 4.6",
		`action="/admin/llm-models/22222222-2222-2222-2222-222222222222/action"`,
		`value="unretire"`,
		`value="retire"`,
		`value="set_replacement"`,
		"platform-wide",
		"Platform model admins",
		`action="/admin/platform-model-admins/id-c0/p-kai/revoke"`,
		"Add a model",
		`action="/admin/llm-models/create"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Models tab missing %q", want)
		}
	}
}

// TestHandleAdmin_ModelsTabReadOnlyForNonPlatformAdmin covers a caller who IS
// a collective admin (reaches /admin fine) but is NOT a platform model admin
// (ADR-0150) — the gateway 403s the admins list, and the Models tab must
// degrade to read-only: no Retire/replacement actions, no admins-management
// card, and a note explaining the missing role.
func TestHandleAdmin_ModelsTabReadOnlyForNonPlatformAdmin(t *testing.T) {
	reg := fullAdminReg()
	gw := newFake().
		on(http.MethodGet, "/v1/llm/models", http.StatusOK, llmModelsWithRetiredJSON).
		on(http.MethodGet, "/v1/platform/model-admins", http.StatusForbidden, `{"status":"denied"}`)
	s := newTestServer(t, reg, gw, nil)
	rec := httptest.NewRecorder()
	s.handleAdmin(rec, ctxReq(http.MethodGet, "/admin", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Claude Sonnet 4.5",    // the retired model itself still shows
		"platform model-admin", // the explanatory note
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Models tab missing %q", want)
		}
	}
	for _, notWant := range []string{
		"Platform model admins", // the management card must be hidden
		"Add a model",           // the add-model form must be hidden too
		`value="retire"`,        // no mutating actions
		`value="set_replacement"`,
	} {
		if strings.Contains(body, notWant) {
			t.Errorf("Models tab should NOT contain %q for a non-platform-admin", notWant)
		}
	}
}

const adminHandlesPath = "/v1/admin/external-identities"

func TestHandleAdmin_heldHandles(t *testing.T) {
	page := func(t *testing.T, reg *fakeCaller) string {
		t.Helper()
		rec := httptest.NewRecorder()
		newTestServer(t, reg, nil, nil).handleAdmin(rec, ctxReq(http.MethodGet, "/admin", "", nil))
		return rec.Body.String()
	}

	body := page(t, fullAdminReg().on(http.MethodGet, adminHandlesPath, http.StatusOK, `{
		"held":[{"identity_id":"h1","username":"lee","adapter":"github","address":"octo-lee","integration_name":"c0 github","proven_at":"2026-05-01T10:00:00Z"}],
		"released":[{"identity_id":"h2","adapter":"slack","address":"U0OLD","released_by":"ada","released_at":"2026-06-02T09:00:00Z"}]}`))
	for _, want := range []string{
		"Handles held by deactivated members", "octo-lee", "c0 github", "2026-05-01",
		`action="/admin/handles/h1/release"`, "Messages already credited stay with",
		"Past releases", "U0OLD", "a removed member", "ada", "2026-06-02",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}

	body = page(t, fullAdminReg().on(http.MethodGet, adminHandlesPath, http.StatusOK, `{"held":[],"released":[]}`))
	if !strings.Contains(body, "No deactivated member holds a handle.") || strings.Contains(body, "Past releases") {
		t.Error("with nothing held or released, want the empty state and no releases table")
	}

	body = page(t, fullAdminReg().on(http.MethodGet, adminHandlesPath, http.StatusInternalServerError, `{}`))
	if !strings.Contains(body, "could not be read") || strings.Contains(body, "No deactivated member holds a handle.") {
		t.Error("a failed read must say so, not that none are held")
	}
}

func TestHandleAdminReleaseHandle(t *testing.T) {
	const path = adminHandlesPath + "/h1/release"
	for status, want := range map[int]string{
		http.StatusOK:                  "ok=handle_released",
		http.StatusForbidden:           "err=forbidden",
		http.StatusNotFound:            "err=handle_not_held",
		http.StatusConflict:            "err=handle_holder_active",
		http.StatusInternalServerError: "err=handle_release_failed",
		0:                              "err=handle_unreachable",
	} {
		reg := newFake()
		if status == 0 {
			reg.onErr(http.MethodPost, path, errMeterDown)
		} else {
			reg.on(http.MethodPost, path, status, `{}`)
		}
		rec := httptest.NewRecorder()
		newTestServer(t, reg, nil, nil).handleAdminReleaseHandle(rec,
			ctxReq(http.MethodPost, "/admin/handles/h1/release", "", map[string]string{"id": "h1"}))
		if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || loc != "/admin?"+want+"#members" {
			t.Errorf("registry %d: %d %q, want %q", status, rec.Code, loc, want)
		}
		if flash, errMsg := adminFlash(url.Values{strings.Split(want, "=")[0]: {strings.Split(want, "=")[1]}}); flash == "" && errMsg == "" {
			t.Errorf("no message for %q", want)
		}
	}
}
