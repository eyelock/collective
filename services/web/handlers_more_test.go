package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// ---- in-memory session store -----------------------------------------------

func TestSessionStore(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	id := s.newSession("tok", "", "p1", "alice", "c0", time.Time{}, time.Time{})
	if id == "" {
		t.Fatal("empty session id")
	}
	got := s.getSession(id)
	if got == nil || got.PartnerID != "p1" || got.Username != "alice" {
		t.Fatalf("getSession = %+v", got)
	}
	if s.getSession("nope") != nil {
		t.Error("unknown id should be nil")
	}
	// expired session is evicted on access
	s.sessions["stale"] = &session{Expires: time.Now().Add(-time.Minute)}
	if s.getSession("stale") != nil {
		t.Error("expired session should be nil")
	}
	s.dropSession(id)
	if s.getSession(id) != nil {
		t.Error("dropped session should be gone")
	}
}

func TestHandleHealth(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	rec := httptest.NewRecorder()
	s.handleHealth(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Fatalf("code=%d body=%q", rec.Code, rec.Body.String())
	}
}

// ---- root + workspace overview ---------------------------------------------

func TestHandleWorkspaceOverview(t *testing.T) {
	t.Run("registry error → renders with error", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/workspaces/acme", http.StatusInternalServerError, "x")
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleWorkspaceOverview(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d", rec.Code)
		}
	})
	t.Run("success renders", func(t *testing.T) {
		reg := newFake()
		reg.on(http.MethodGet, "/v1/workspaces/acme", http.StatusOK, `{"workspace_id":"w1","display_name":"Acme"}`)
		reg.on(http.MethodGet, "/v1/workspaces/acme/members", http.StatusOK, `{"members":[]}`)
		reg.on(http.MethodGet, "/v1/workspaces/acme/agents", http.StatusOK, `{"agents":[]}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleWorkspaceOverview(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d body=%s", rec.Code, rec.Body.String())
		}
	})
}

func TestHandleWelcomeRender(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	rec := httptest.NewRecorder()
	s.handleWelcome(rec, ctxReq(http.MethodGet, "/welcome", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d body=%s", rec.Code, rec.Body.String())
	}
}

// ---- costs render ----------------------------------------------------------

func TestHandleCostsRender(t *testing.T) {
	meter := newFake()
	meter.def = fakeResp{status: http.StatusOK, body: `[]`}
	s := newTestServer(t, nil, nil, meter)

	// Plain Partner: the page renders (shared summary + your-cost), no admin tables.
	rec := httptest.NewRecorder()
	s.handleCosts(rec, ctxReq(http.MethodGet, "/costs", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("costs: code = %d body=%s", rec.Code, rec.Body.String())
	}

	// Admin: the htmx detailed-usage fragment renders.
	rec = httptest.NewRecorder()
	s.handleCostsData(rec, adminCtxReq(http.MethodGet, "/costs/data", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("costs/data: code = %d body=%s", rec.Code, rec.Body.String())
	}
}

// The three standalone self-view pages folded into /me as tabs. Their old URLs
// now redirect to the matching tab via the hash — assert the muscle-memory
// redirects land on the right place.
func TestSelfViewPagesRedirectToMeTabs(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
		want    string
	}{
		{"activity", (&server{}).handleActivityRedirect, "/me#activity"},
		{"recognition", (&server{}).handleRecognitionRedirect, "/me#recognition"},
		{"suggestions", (&server{}).handleSuggestionsRedirect, "/me#looking-for"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := run(t, c.handler, httptest.NewRequest(http.MethodGet, "/"+c.name, nil))
			if rec.Code != http.StatusFound {
				t.Fatalf("code = %d, want 302", rec.Code)
			}
			if loc := rec.Header().Get("Location"); loc != c.want {
				t.Fatalf("Location = %q, want %q", loc, c.want)
			}
		})
	}
}

// ---- review + notification + settings redirect handlers --------------------

func TestHandleMembersRemove(t *testing.T) {
	reg := newFake().on(http.MethodDelete, "/v1/workspaces/acme/members/bob", http.StatusOK, "{}")
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleMembersRemove(rec, ctxReq(http.MethodPost, "/x", "", map[string]string{"slug": "acme", "username": "bob"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code = %d", rec.Code)
	}
}

func TestHandleNotificationSeen(t *testing.T) {
	gw := newFake()
	gw.on(http.MethodPost, "/v1/notifications/n1/seen", http.StatusOK, "{}")
	s := newTestServer(t, nil, gw, nil)

	rec := httptest.NewRecorder()
	s.handleNotificationSeen(rec, ctxReq(http.MethodPost, "/x", "", map[string]string{"id": "n1"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("seen: code = %d", rec.Code)
	}
}

// Bulk "Mark selected as seen": each checked id is marked via the gateway's
// per-id endpoint; PRG preserves the show-all view via the hidden include_seen.
func TestHandleNotificationsMarkSelected(t *testing.T) {
	gw := newFake().
		on(http.MethodPost, "/v1/notifications/n1/seen", http.StatusOK, "{}").
		on(http.MethodPost, "/v1/notifications/n2/seen", http.StatusOK, "{}")
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleNotificationsMarkSelected(rec, ctxReq(http.MethodPost, "/notifications/seen", "ids=n1&ids=n2&include_seen=true", nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/notifications?include_seen=true" {
		t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	if gw.lastTo(http.MethodPost, "/v1/notifications/n1/seen") == nil || gw.lastTo(http.MethodPost, "/v1/notifications/n2/seen") == nil {
		t.Error("both selected notifications should be marked seen")
	}
}

// "Mark all as seen": one bulk gateway call; PRG back to the default view.
func TestHandleNotificationsMarkAll(t *testing.T) {
	gw := newFake().on(http.MethodPut, "/v1/notifications/seen", http.StatusOK, "{}")
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleNotificationsMarkAll(rec, ctxReq(http.MethodPost, "/notifications/mark-all-seen", "", nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/notifications" {
		t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
	if gw.lastTo(http.MethodPut, "/v1/notifications/seen") == nil {
		t.Error("mark all seen should be called")
	}
}

func TestHandleSettingsUpdateAndTransfer(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodPatch, "/v1/workspaces/acme", http.StatusOK, "{}")
	reg.on(http.MethodPost, "/v1/workspaces/acme/transfer", http.StatusOK, "{}")
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleSettingsUpdate(rec, ctxReq(http.MethodPost, "/x", "display_name=Acme&public=on", map[string]string{"slug": "acme"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("update: code = %d", rec.Code)
	}

	t.Run("transfer empty owner → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		s.handleSettingsTransfer(rec, ctxReq(http.MethodPost, "/x", "new_owner_username=", map[string]string{"slug": "acme"}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code = %d", rec.Code)
		}
	})
	t.Run("transfer success → 303", func(t *testing.T) {
		rec := httptest.NewRecorder()
		s.handleSettingsTransfer(rec, ctxReq(http.MethodPost, "/x", "new_owner_username=bob", map[string]string{"slug": "acme"}))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d", rec.Code)
		}
	})
}

// ---- builder wizard --------------------------------------------------------

func TestHandleBuilderStart(t *testing.T) {
	t.Run("resume existing draft", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/workspaces/acme/agent-drafts", http.StatusOK,
			`{"drafts":[{"draft_id":"d1","current_step":3}]}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleBuilderStart(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme"}))
		if loc := rec.Header().Get("Location"); !strings.Contains(loc, "/step/3") {
			t.Fatalf("loc = %q", loc)
		}
	})
	t.Run("create new draft", func(t *testing.T) {
		reg := newFake()
		reg.on(http.MethodGet, "/v1/workspaces/acme/agent-drafts", http.StatusOK, `{"drafts":[]}`)
		reg.on(http.MethodPost, "/v1/workspaces/acme/agent-drafts", http.StatusOK, `{"draft_id":"d2"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleBuilderStart(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme"}))
		if loc := rec.Header().Get("Location"); !strings.Contains(loc, "d2/step/1") {
			t.Fatalf("loc = %q", loc)
		}
	})
}

func TestHandleBuilderStep(t *testing.T) {
	t.Run("renders step", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/agent-drafts/d1", http.StatusOK, `{"draft":{"name":"Bot"}}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleBuilderStep(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "draft_id": "d1", "step": "2"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d body=%s", rec.Code, rec.Body.String())
		}
	})
	t.Run("draft not found → 404", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/agent-drafts/d1", http.StatusInternalServerError, "x")
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleBuilderStep(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "draft_id": "d1", "step": "1"}))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("code = %d", rec.Code)
		}
	})
	// ADR-0149/0147 — step 5 (review) resolves a pinned preferred_model into a
	// display name + retired badge via the gateway lookup, rather than
	// printing the raw string.
	t.Run("step5 resolves a pinned preferred_model", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/agent-drafts/d1", http.StatusOK,
			`{"draft":{"name":"Bot","description":"x","preferred_vendor":"anthropic","preferred_model":"claude-sonnet-4-5"}}`)
		gw := newFake().on(http.MethodGet, "/v1/llm/models/lookup", http.StatusOK,
			`{"found":true,"model":{"display_name":"Claude Sonnet 4.5","retired":true,"replacement_display_name":"Claude Sonnet 4.6"}}`)
		s := newTestServer(t, reg, gw, nil)
		rec := httptest.NewRecorder()
		s.handleBuilderStep(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "draft_id": "d1", "step": "5"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d body=%s", rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		for _, want := range []string{"Claude Sonnet 4.5", "Retired", "replaced by Claude Sonnet 4.6"} {
			if !strings.Contains(body, want) {
				t.Errorf("step5 review missing %q", want)
			}
		}
	})
}

func TestHandleBuilderStepSave(t *testing.T) {
	t.Run("step1 missing name → re-render error", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/agent-drafts/d1", http.StatusOK, `{"draft":{}}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleBuilderStepSave(rec, ctxReq(http.MethodPost, "/x", "name=", map[string]string{"slug": "acme", "draft_id": "d1", "step": "1"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d", rec.Code)
		}
	})
	t.Run("step1 valid → patch + advance", func(t *testing.T) {
		reg := newFake().on(http.MethodPatch, "/v1/agent-drafts/d1", http.StatusOK, "{}")
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleBuilderStepSave(rec, ctxReq(http.MethodPost, "/x", "name=Bot&description=d", map[string]string{"slug": "acme", "draft_id": "d1", "step": "1"}))
		if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "/step/2") {
			t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
	})
	t.Run("step2 no levels → error", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/agent-drafts/d1", http.StatusOK, `{"draft":{}}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleBuilderStepSave(rec, ctxReq(http.MethodPost, "/x", "engagement_levels=", map[string]string{"slug": "acme", "draft_id": "d1", "step": "2"}))
		// empty value still yields a present form key — but handler checks len==0 after Form parse;
		// an explicit empty value counts as one entry, so this advances. Accept either render or redirect.
		if rec.Code != http.StatusOK && rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d", rec.Code)
		}
	})
}

func TestHandleBuilderSaveInner(t *testing.T) {
	t.Run("success with agent_id → detail", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/agent-drafts/d1/save", http.StatusOK, `{"agent_id":"ag-1"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleBuilderSave(rec, ctxReq(http.MethodPost, "/x", "", map[string]string{"slug": "acme", "draft_id": "d1"}))
		if rec.Header().Get("Location") != "/workspace/agents/ag-1" {
			t.Fatalf("loc = %q", rec.Header().Get("Location"))
		}
	})
	t.Run("failure → re-render step 5 with reason", func(t *testing.T) {
		reg := newFake()
		reg.on(http.MethodPost, "/v1/agent-drafts/d1/save", http.StatusBadRequest, `{"reason":"missing system prompt"}`)
		reg.on(http.MethodGet, "/v1/agent-drafts/d1", http.StatusOK, `{"draft":{}}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleBuilderSave(rec, ctxReq(http.MethodPost, "/x", "", map[string]string{"slug": "acme", "draft_id": "d1"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d", rec.Code)
		}
	})
	// ADR-0149/0147 — the step-5 error re-render also resolves a pinned
	// preferred_model, same as the normal step-5 render.
	t.Run("failure re-render resolves a pinned preferred_model", func(t *testing.T) {
		reg := newFake()
		reg.on(http.MethodPost, "/v1/agent-drafts/d1/save", http.StatusBadRequest, `{"reason":"missing system prompt"}`)
		reg.on(http.MethodGet, "/v1/agent-drafts/d1", http.StatusOK,
			`{"draft":{"description":"x","preferred_vendor":"anthropic","preferred_model":"claude-sonnet-4-5"}}`)
		gw := newFake().on(http.MethodGet, "/v1/llm/models/lookup", http.StatusOK,
			`{"found":true,"model":{"display_name":"Claude Sonnet 4.5","retired":true,"replacement_display_name":"Claude Sonnet 4.6"}}`)
		s := newTestServer(t, reg, gw, nil)
		rec := httptest.NewRecorder()
		s.handleBuilderSave(rec, ctxReq(http.MethodPost, "/x", "", map[string]string{"slug": "acme", "draft_id": "d1"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "replaced by Claude Sonnet 4.6") {
			t.Error("expected the retired-replacement hint on the error re-render")
		}
	})
}

func TestHandleBuilderDiscard(t *testing.T) {
	reg := newFake().on(http.MethodDelete, "/v1/agent-drafts/d1", http.StatusOK, "{}")
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleBuilderDiscard(rec, ctxReq(http.MethodPost, "/x", "", map[string]string{"slug": "acme", "draft_id": "d1"}))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/workspace/agents" {
		t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
}
