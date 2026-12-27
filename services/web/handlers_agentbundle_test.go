package main

import (
	"html"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// P1a: the agent-detail bundle fragment must surface the "Get this agent locally"
// install command for ANY agent — including a wizard-built, plugin-less one. The
// handler idempotently ensures the agent has a plugin (registry side) and then
// renders the ynh install command + PAT link + ZIP fallback.
func TestAgentBundleFragment_ShowsInstallForPluginlessAgent(t *testing.T) {
	reg := newFake().
		// Ensure succeeds: the registry created (or found) a plugin for the agent.
		on(http.MethodPost, "/v1/agents/ag-1/plugin/ensure", http.StatusOK, `{"status":"ok","plugin_id":"pl-new"}`).
		// No co-bundled agents and a single workspace agent (this one).
		on(http.MethodGet, "/v1/agents/ag-1/bundle/members", http.StatusOK, `{"agents":[]}`).
		on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[{"agent_id":"ag-1","name":"poet"}]}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleAgentBundleFragment(rec, ctxReq(http.MethodGet, "/workspace/agents/ag-1/bundle", "",
		map[string]string{"slug": "alice", "id": "ag-1"}))

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()

	// The install command must render even though the agent had no plugin.
	if !strings.Contains(body, "Get this agent locally") {
		t.Errorf("install block heading missing")
	}
	if !strings.Contains(body, `ynh install "/git/c-uuid/alice/pl-new"`) {
		t.Errorf("ynh install command missing or wrong git URL; body:\n%s", body)
	}
	// PAT link + ZIP fallback present.
	if !strings.Contains(body, "/workspaces/alice/tokens") {
		t.Errorf("PAT management link missing")
	}
	if !strings.Contains(body, "?format=zip") {
		t.Errorf("ZIP fallback URL missing")
	}
	// The ensure step must actually have been attempted.
	if reg.lastTo(http.MethodPost, "/v1/agents/ag-1/plugin/ensure") == nil {
		t.Errorf("expected plugin ensure to be called")
	}
}

// Each page gives the address of its own plugin: two agents in two plugins of one
// workspace are not given the same one. The agent page also names the plugin,
// because installing it brings any other agents in it.
func TestInstallAddress_NamesThePagesOwnPlugin(t *testing.T) {
	reg := newFake().
		on(http.MethodPost, "/v1/agents/ag-1/plugin/ensure", http.StatusOK, `{"status":"ok","plugin_id":"pl-1"}`).
		on(http.MethodPost, "/v1/agents/ag-2/plugin/ensure", http.StatusOK, `{"status":"ok","plugin_id":"pl-2"}`).
		on(http.MethodGet, "/v1/plugins/pl-1", http.StatusOK, `{"id":"pl-1","name":"poetry","version":"0.1.0"}`).
		on(http.MethodGet, "/v1/plugins/pl-2", http.StatusOK, `{"id":"pl-2","name":"property","version":"0.1.0"}`)
	s := newTestServer(t, reg, nil, nil)

	for _, tc := range []struct{ agent, plugin, name, other string }{
		{"ag-1", "pl-1", "poetry", "pl-2"},
		{"ag-2", "pl-2", "property", "pl-1"},
	} {
		pages := map[string]http.HandlerFunc{
			"agent page":  s.handleAgentBundleFragment,
			"plugin page": s.handlePluginDetail,
		}
		for page, handle := range pages {
			rec := httptest.NewRecorder()
			handle(rec, ctxReq(http.MethodGet, "/", "",
				map[string]string{"slug": "alice", "id": tc.agent, "plugin_id": tc.plugin}))
			body := html.UnescapeString(rec.Body.String())
			for _, want := range []string{
				`ynh install "/git/c-uuid/alice/` + tc.plugin + `"`,
				"/git/c-uuid/alice/" + tc.plugin + "?format=zip",
			} {
				if !strings.Contains(body, want) {
					t.Errorf("%s of %s: want %q", page, tc.plugin, want)
				}
			}
			if strings.Contains(body, "/git/c-uuid/alice/"+tc.other) {
				t.Errorf("%s of %s shows %s's address", page, tc.plugin, tc.other)
			}
			link := `<a href="/workspaces/alice/plugins/` + tc.plugin + `">` + tc.name + `</a>`
			if page == "agent page" && !strings.Contains(body, link) {
				t.Errorf("agent page does not link its plugin: want %q", link)
			}
		}
	}
}

// When the ensure step fails (e.g. caller is not the owner), the install block is
// omitted gracefully — the fragment still renders the bundle management UI without
// erroring the page.
func TestAgentBundleFragment_OmitsInstallWhenEnsureFails(t *testing.T) {
	reg := newFake().
		on(http.MethodPost, "/v1/agents/ag-1/plugin/ensure", http.StatusForbidden, `{"status":"denied"}`).
		on(http.MethodGet, "/v1/agents/ag-1/bundle/members", http.StatusOK, `{"agents":[]}`).
		on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[{"agent_id":"ag-1","name":"poet"}]}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleAgentBundleFragment(rec, ctxReq(http.MethodGet, "/workspace/agents/ag-1/bundle", "",
		map[string]string{"slug": "alice", "id": "ag-1"}))

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 (never error the page), got %d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "Get this agent locally") {
		t.Errorf("install block must be omitted when ensure fails")
	}
	// The Bundle management section still renders.
	if !strings.Contains(body, "Bundle") {
		t.Errorf("bundle management section should still render")
	}
}

// The agent page says which of the listed agents the bundle does not hold, and
// says so for the page's own agent when it is the hidden one.
func TestAgentBundleFragment_SaysWhatTheBundleDoesNotHold(t *testing.T) {
	const (
		mark = "hidden, not in the bundle"
		self = "This agent is hidden, so the bundle does not hold it"
		held = "The bundle contains the agent definition"
	)
	for _, tc := range []struct {
		name, members, agents string
		want, not             []string
	}{
		{
			name:    "a hidden member",
			members: `{"agents":[{"id":"ag-2","name":"shy","hidden_at":"2026-01-01T00:00:00Z"}]}`,
			agents:  `{"agents":[{"agent_id":"ag-1","name":"poet"}]}`,
			want:    []string{mark, held}, not: []string{self},
		},
		{
			name:    "this agent hidden",
			members: `{"agents":[{"id":"ag-2","name":"bold"}]}`,
			agents:  `{"agents":[{"agent_id":"ag-1","name":"poet","hidden_at":"2026-01-01T00:00:00Z"}]}`,
			want:    []string{self}, not: []string{mark, held},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := newFake().
				on(http.MethodPost, "/v1/agents/ag-1/plugin/ensure", http.StatusOK, `{"status":"ok","plugin_id":"pl-1"}`).
				on(http.MethodGet, "/v1/agents/ag-1/bundle/members", http.StatusOK, tc.members).
				on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, tc.agents)
			s := newTestServer(t, reg, nil, nil)

			rec := httptest.NewRecorder()
			s.handleAgentBundleFragment(rec, ctxReq(http.MethodGet, "/workspace/agents/ag-1/bundle", "",
				map[string]string{"slug": "alice", "id": "ag-1"}))
			body := rec.Body.String()
			for _, w := range tc.want {
				if !strings.Contains(body, w) {
					t.Errorf("missing %q; body:\n%s", w, body)
				}
			}
			for _, n := range tc.not {
				if strings.Contains(body, n) {
					t.Errorf("unexpected %q; body:\n%s", n, body)
				}
			}
		})
	}
}

func TestPluginDetail_SaysWithdrawnAndHiddenAgentsAreLeftOut(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/plugins/pl-1", http.StatusOK, `{"id":"pl-1","name":"poetry","version":"0.1.0"}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handlePluginDetail(rec, ctxReq(http.MethodGet, "/workspaces/alice/plugins/pl-1", "",
		map[string]string{"slug": "alice", "id": "pl-1"}))
	body := rec.Body.String()
	if !strings.Contains(body, "Withdrawn and hidden agents are left out") {
		t.Errorf("page does not say what is left out; body:\n%s", body)
	}
	if strings.Contains(body, "All agents and skills are included") {
		t.Errorf("page still says everything is included")
	}
}

// Removing an agent from a bundle calls the registry's bundle member address.
func TestAgentBundleRemove_CallsTheMemberAddress(t *testing.T) {
	reg := newFake().
		on(http.MethodDelete, "/v1/agents/ag-1/bundle/members/ag-2", http.StatusOK, `{"status":"ok"}`)
	s := newTestServer(t, reg, nil, nil)

	s.handleAgentBundleRemove(httptest.NewRecorder(), ctxReq(http.MethodPost, "/workspace/agents/ag-1/bundle/remove/ag-2", "",
		map[string]string{"slug": "alice", "id": "ag-1", "other_id": "ag-2"}))

	const want = "/v1/agents/ag-1/bundle/members/ag-2"
	for _, req := range reg.seen {
		if req.method == http.MethodDelete && req.path == want {
			return
		}
	}
	t.Errorf("no DELETE %s among the registry calls: %v", want, reg.seen)
}

// Both pickers offer only agents worth picking. The rows are keyed agent_id, as
// the registry sends them; the bundle members are keyed id.
func TestAgentPickers_OfferOnlyAgentsWorthPicking(t *testing.T) {
	const agents = `{"agents":[
		{"agent_id":"ag-1","name":"self"},
		{"agent_id":"ag-2","name":"member"},
		{"agent_id":"ag-3","name":"free"},
		{"agent_id":"ag-4","name":"gone","withdrawn_at":"2026-01-01T00:00:00Z"},
		{"agent_id":"ag-5","name":"shy","hidden_at":"2026-01-01T00:00:00Z"}]}`
	const all = "ag-1 ag-2 ag-3 ag-4 ag-5"

	for _, tc := range []struct {
		page, primary string
		want          []string
		current       string // the option shown but not pickable
	}{
		{page: "add to bundle", want: []string{"ag-3"}},
		{page: "primary agent, none set", want: []string{"ag-1", "ag-2", "ag-3"}},
		{page: "primary agent, a live one", primary: "ag-2", want: []string{"ag-1", "ag-2", "ag-3"}},
		{page: "primary agent, a withdrawn one", primary: "ag-4",
			want: []string{"ag-1", "ag-2", "ag-3", "ag-4"}, current: "gone (withdrawn, not in the bundle)"},
		{page: "primary agent, a hidden one", primary: "ag-5",
			want: []string{"ag-1", "ag-2", "ag-3", "ag-5"}, current: "shy (hidden, not in the bundle)"},
	} {
		t.Run(tc.page, func(t *testing.T) {
			plugin := `{"id":"pl-1","name":"poetry","version":"0.1.0"}`
			if tc.primary != "" {
				plugin = `{"id":"pl-1","name":"poetry","version":"0.1.0","primary_agent_id":"` + tc.primary + `"}`
			}
			reg := newFake().
				on(http.MethodPost, "/v1/agents/ag-1/plugin/ensure", http.StatusOK, `{"status":"ok","plugin_id":"pl-1"}`).
				on(http.MethodGet, "/v1/agents/ag-1/bundle/members", http.StatusOK, `{"agents":[{"id":"ag-2","name":"member"}]}`).
				on(http.MethodGet, "/v1/plugins/pl-1", http.StatusOK, plugin).
				on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, agents)
			s := newTestServer(t, reg, nil, nil)

			handle := s.handlePluginDetail
			if tc.page == "add to bundle" {
				handle = s.handleAgentBundleFragment
			}
			rec := httptest.NewRecorder()
			handle(rec, ctxReq(http.MethodGet, "/", "",
				map[string]string{"slug": "alice", "id": "ag-1", "plugin_id": "pl-1"}))
			body := rec.Body.String()

			for _, id := range strings.Fields(all) {
				offered := strings.Contains(body, `<option value="`+id+`"`)
				if want := slices.Contains(tc.want, id); offered != want {
					t.Errorf("%s offered = %v, want %v", id, offered, want)
				}
			}
			words := strings.Join(strings.Fields(body), " ")
			if tc.current == "" {
				if strings.Contains(words, "disabled>") {
					t.Errorf("no option should be disabled; body:\n%s", body)
				}
			} else if !strings.Contains(words, "selected disabled> "+tc.current) {
				t.Errorf("want the current primary shown, selected and disabled, as %q; body:\n%s", tc.current, body)
			}
		})
	}
}
