// handlers_renders_test.go — full-page render, billing, and welcome handler tests.
// Shared test infra (newTestServer, newFake, ctxReq, etc.) is in seam_test.go.
package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ---- full-page render handlers ---------------------------------------------

func TestHandleAgentsList(t *testing.T) {
	t.Run("registry error → page renders with error", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/workspaces/acme/agents", http.StatusInternalServerError, "x")
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentsList(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d", rec.Code)
		}
	})
	t.Run("success renders agents", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/workspaces/acme/agents", http.StatusOK, `{"agents":[{"agent_id":"a1","name":"Bot"}]}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentsList(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d body=%s", rec.Code, rec.Body.String())
		}
	})
}

func TestHandleAgentDetail(t *testing.T) {
	t.Run("agent not found is a 404", func(t *testing.T) {
		// Also the collective-agent guard (ADR-0094/0095): a workspace-less
		// collective agent never appears in a workspace listing, so it 404s here.
		reg := newFake().on(http.MethodGet, "/v1/workspaces/acme/agents", http.StatusOK, `{"agents":[]}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "id": "a1"}))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("code = %d, want 404", rec.Code)
		}
	})
	t.Run("found renders detail", func(t *testing.T) {
		reg := newFake()
		reg.on(http.MethodGet, "/v1/workspaces/acme/agents", http.StatusOK, `{"agents":[{"agent_id":"a1","name":"Bot"}]}`)
		reg.on(http.MethodGet, "/v1/agents/a1/acls", http.StatusOK, `{"acls":[]}`)
		reg.on(http.MethodGet, "/v1/agents/a1/acls/effective", http.StatusOK, `{"effective":[]}`)
		reg.on(http.MethodGet, "/v1/agents/a1/acls/history", http.StatusOK, `{"history":[]}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "id": "a1"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d body=%s", rec.Code, rec.Body.String())
		}
	})
}

func TestRenderHandlersFromGateway(t *testing.T) {
	cases := []struct {
		name    string
		path    string
		resp    string
		handler func(s *server, w http.ResponseWriter, r *http.Request)
	}{
		{"notifications", "/v1/notifications", `[]`, (*server).handleNotifications},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gw := newFake().on(http.MethodGet, tc.path, http.StatusOK, tc.resp)
			s := newTestServer(t, nil, gw, nil)
			rec := httptest.NewRecorder()
			tc.handler(s, rec, ctxReq(http.MethodGet, "/x", "", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("%s: code = %d body=%s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestHandleMembersAndSettingsRender(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/workspaces/acme/members", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/workspaces/acme", http.StatusOK, `{"workspace_id":"w1","display_name":"Acme"}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleMembers(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("members: code = %d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.handleSettings(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("settings: code = %d body=%s", rec.Code, rec.Body.String())
	}
}

// ---- costs detailed-usage explorer (meter peer) ----------------------------

func TestFillCostsDetailData(t *testing.T) {
	t.Run("rows + status split", func(t *testing.T) {
		meter := newFake()
		// group_by=agent rows, then the second group_by=status query
		meter.def = fakeResp{status: http.StatusOK, body: `{"results":[{"interaction_count":3,"status":"ok"},{"interaction_count":1,"status":"denied"}]}`}
		s := newTestServer(t, nil, nil, meter)
		d := &CostsDetail{GroupBy: "agent"}
		s.fillCostsDetailData(ctxReq(http.MethodGet, "/x", "", nil), testSession(), d)
		if d.TotalCount != 4 {
			t.Errorf("TotalCount = %d", d.TotalCount)
		}
		if d.OKCount != 3 || d.Denied != 1 {
			t.Errorf("split OK=%d denied=%d", d.OKCount, d.Denied)
		}
	})
	t.Run("meter non-200 → d.Error", func(t *testing.T) {
		meter := newFake()
		meter.def = fakeResp{status: http.StatusInternalServerError, body: "boom"}
		s := newTestServer(t, nil, nil, meter)
		d := &CostsDetail{GroupBy: "agent"}
		s.fillCostsDetailData(ctxReq(http.MethodGet, "/x", "", nil), testSession(), d)
		if d.Error == "" {
			t.Error("expected d.Error set")
		}
	})
}

// The admin detailed-usage filters are name <select>s (ADR-0073, no UUIDs):
// caller = members (value=partner_id), agent = agents (value=agent_id).
func TestHandleCostsDetailFiltersAreNameSelects(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK,
		`[{"partner_id":"p1","username":"kai"}]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[{"partner_id":"p1","username":"kai"}]}`)
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK,
		`[{"agent_id":"a1","name":"Helper"}]`)
	reg.on(http.MethodGet, "/v1/workspaces/"+tUser+"/agents", http.StatusOK, `{"agents":[]}`)
	reg.on(http.MethodGet, "/v1/billing/policy", http.StatusOK, policyJSON)
	meter := newFake().on(http.MethodGet, "/v1/usage", http.StatusOK, `{"results":[]}`)
	s := newTestServer(t, reg, nil, meter)
	rec := httptest.NewRecorder()
	// Admin render — the detailed explorer is an admin-only section.
	s.handleCosts(rec, adminCtxReq(http.MethodGet, "/costs", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`name="caller">`, `— all callers —`, `<option value="p1"`, `kai`,
		`name="agent">`, `— all agents —`, `<option value="a1"`, `Helper`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("costs detailed-usage missing %q", want)
		}
	}
	// No-UUID rule: the old raw-UUID text inputs and placeholders are gone.
	for _, gone := range []string{`partner UUID`, `agent UUID`, `type="text" name="caller"`, `type="text" name="agent"`} {
		if strings.Contains(body, gone) {
			t.Errorf("costs page still contains removed UUID control %q", gone)
		}
	}
}

func TestHandleCostsDownload(t *testing.T) {
	t.Run("success writes csv", func(t *testing.T) {
		meter := newFake().on(http.MethodGet, "/v1/usage", http.StatusOK, "a,b\n1,2\n")
		s := newTestServer(t, nil, nil, meter)
		rec := httptest.NewRecorder()
		s.handleCostsDownload(rec, adminCtxReq(http.MethodGet, "/costs/download", "", nil))
		if rec.Code != http.StatusOK || rec.Body.String() != "a,b\n1,2\n" {
			t.Fatalf("code=%d body=%q", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Header().Get("Content-Disposition"), "usage.csv") {
			t.Errorf("missing content-disposition")
		}
	})
	t.Run("meter error → 502", func(t *testing.T) {
		meter := newFake().onErr(http.MethodGet, "/v1/usage", errMeterDown)
		s := newTestServer(t, nil, nil, meter)
		rec := httptest.NewRecorder()
		s.handleCostsDownload(rec, adminCtxReq(http.MethodGet, "/costs/download", "", nil))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("code = %d", rec.Code)
		}
	})
}

// ---- bell badge (central UnseenCount injection) ----------------------------

func TestUnseenCountHelper(t *testing.T) {
	t.Run("counts unseen list length", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, "/v1/notifications", http.StatusOK,
			`[{"id":"n1"},{"id":"n2"},{"id":"n3"}]`)
		s := newTestServer(t, nil, gw, nil)
		n, capped, _ := s.unseenCount(ctxReq(http.MethodGet, "/x", "", nil).Context(), testSession())
		if n != 3 || capped {
			t.Fatalf("count=%d capped=%v, want 3,false", n, capped)
		}
	})
	t.Run("has_more caps at unseenBadgeCap", func(t *testing.T) {
		gw := newFake().onList(http.MethodGet, "/v1/notifications", http.StatusOK,
			`[{"id":"n1"}]`, `</v1/notifications?limit=50&offset=50>; rel="next"`)
		s := newTestServer(t, nil, gw, nil)
		n, capped, _ := s.unseenCount(ctxReq(http.MethodGet, "/x", "", nil).Context(), testSession())
		if n != unseenBadgeCap || !capped {
			t.Fatalf("count=%d capped=%v, want %d,true", n, capped, unseenBadgeCap)
		}
	})
	t.Run("gateway error → 0, never panics", func(t *testing.T) {
		gw := newFake().onErr(http.MethodGet, "/v1/notifications", errMeterDown)
		s := newTestServer(t, nil, gw, nil)
		n, capped, _ := s.unseenCount(ctxReq(http.MethodGet, "/x", "", nil).Context(), testSession())
		if n != 0 || capped {
			t.Fatalf("count=%d capped=%v, want 0,false", n, capped)
		}
	})
}

// The badge is wired globally through renderStatus, so ANY authenticated
// full-page render lights it up from one gateway read. handleMembers stands in
// for "some arbitrary page".
func TestBellBadgePopulatedOnPageRender(t *testing.T) {
	t.Run("badge shows when unseen > 0", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/workspaces/acme/members", http.StatusOK, `[]`)
		gw := newFake().on(http.MethodGet, "/v1/notifications", http.StatusOK,
			`[{"id":"n1"},{"id":"n2"}]`)
		s := newTestServer(t, reg, gw, nil)
		rec := httptest.NewRecorder()
		s.handleMembers(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme"}))
		body := rec.Body.String()
		if !strings.Contains(body, `col-bell-badge`) || !strings.Contains(body, `>2<`) {
			t.Errorf("expected bell badge showing 2, got: %s", body)
		}
	})
	t.Run("no badge when zero unseen", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/workspaces/acme/members", http.StatusOK, `[]`)
		gw := newFake().on(http.MethodGet, "/v1/notifications", http.StatusOK, `[]`)
		s := newTestServer(t, reg, gw, nil)
		rec := httptest.NewRecorder()
		s.handleMembers(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme"}))
		if strings.Contains(rec.Body.String(), "col-bell-badge") {
			t.Error("badge should not render when zero unseen")
		}
	})
	t.Run("capped count renders 50+", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/workspaces/acme/members", http.StatusOK, `[]`)
		gw := newFake().onList(http.MethodGet, "/v1/notifications", http.StatusOK,
			`[{"id":"n1"}]`, `</v1/notifications?limit=50&offset=50>; rel="next"`)
		s := newTestServer(t, reg, gw, nil)
		rec := httptest.NewRecorder()
		s.handleMembers(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme"}))
		if !strings.Contains(rec.Body.String(), "50+") {
			t.Errorf("expected capped badge '50+', got: %s", rec.Body.String())
		}
	})
}

// ---- welcome (onboarding progress) -----------------------------------------

func TestWelcomePageProgress(t *testing.T) {
	mk := func(ws, agents, mp string) *fakeCaller {
		f := newFake()
		f.on(http.MethodGet, "/v1/workspaces/"+tUser, http.StatusOK, ws)
		f.on(http.MethodGet, "/v1/workspaces/"+tUser+"/agents", http.StatusOK, agents)
		f.on(http.MethodGet, "/v1/partners/"+tUser+"/marketplace.json", http.StatusOK, mp)
		return f
	}
	cases := []struct {
		name         string
		ws, ag, mp   string
		wantProgress int
	}{
		{"nothing", `{}`, `{"agents":[]}`, `{"plugins":[]}`, 0},
		{"workspace only", `{"workspace_id":"w1"}`, `{"agents":[]}`, `{"plugins":[]}`, 1},
		{"plus agent", `{"workspace_id":"w1"}`, `{"agents":[{"agent_id":"a1"}]}`, `{"plugins":[]}`, 2},
		{"plus publish", `{"workspace_id":"w1"}`, `{"agents":[{"agent_id":"a1"}]}`, `{"plugins":[{"name":"x"}]}`, 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer(t, mk(tc.ws, tc.ag, tc.mp), nil, nil)
			page := s.welcomePage(ctxReq(http.MethodGet, "/x", "", nil), testSession())
			if page.Progress != tc.wantProgress {
				t.Errorf("Progress = %d, want %d", page.Progress, tc.wantProgress)
			}
		})
	}
}

func TestHandleWelcomeAsk(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/interactions", http.StatusOK, `{"result":{"guidance":"**publish** your agent"}}`)
	// The guide is resolved by name (collective-owned, #222) before the interact
	// call; the registry list answers the ?q=onboarding-guide lookup.
	reg := newFake().on(http.MethodGet, "/v1/agents", http.StatusOK,
		`[{"agent_id":"og-1","name":"onboarding-guide","owner_scope":"collective"}]`)
	s := newTestServer(t, reg, gw, nil)
	rec := httptest.NewRecorder()
	s.handleWelcomeAsk(rec, ctxReq(http.MethodPost, "/welcome/ask", "question=hi", nil))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "publish") {
		t.Fatalf("code=%d body=%s", rec.Code, body)
	}
	// The guide's reply is markdown — it must render, not show raw ** markers.
	if !strings.Contains(body, "<strong>publish</strong>") {
		t.Errorf("guide response should render markdown, got: %s", body)
	}
}
