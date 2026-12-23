package main

import (
	"net/http"
	"testing"
)

// The name resolver kills the UUID display bug (ADR-0073 global rule): an agent
// assignee must render as its NAME, never "10000000 (agent)". This drives the
// resolver off /v1/members + /v1/agents + the caller's workspace agents and
// asserts person/agent resolution plus the no-UUID fallbacks.
func TestNameResolver_resolvesNamesNeverUUIDs(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/members", http.StatusOK,
		`[{"partner_id":"p-priya","username":"priya","display_name":"Priya Okonkwo"}]`)
	reg.on(http.MethodGet, "/v1/members/names", http.StatusOK, `{"names":[{"partner_id":"p-priya","username":"priya","display_name":"Priya Okonkwo"}]}`)
	// Collective-wide published agents (the "results" key).
	reg.on(http.MethodGet, "/v1/agents", http.StatusOK,
		`[{"agent_id":"ag-pub","name":"Event Photos","owner_username":"priya"}]`)
	// The caller's own (possibly unpublished) agents (the "agents" key).
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK,
		`{"agents":[{"agent_id":"ag-mine","name":"onboarding-guide"}]}`)

	s := newTestServer(t, reg, nil, nil)
	res := s.newResolver(ctxReq(http.MethodGet, "/", "", nil).Context(), testSession())

	if got := res.person("p-priya", ""); got != "priya" {
		t.Errorf("person(p-priya) = %q, want priya", got)
	}
	// Published + own agents both resolve to their NAME (suffixed "(agent)").
	if got := res.agent("ag-pub", ""); got != "Event Photos (agent)" {
		t.Errorf("agent(ag-pub) = %q, want Event Photos (agent)", got)
	}
	if got := res.agent("ag-mine", ""); got != "onboarding-guide (agent)" {
		t.Errorf("agent(ag-mine) = %q, want onboarding-guide (agent)", got)
	}

	// The bug: an UNRESOLVED agent id must NOT leak the id ("10000000 (agent)").
	if got := res.agent("10000000-0000-0000-0000-000000000000", ""); got == "10000000 (agent)" || got == "10000000-0000-0000-0000-000000000000 (agent)" {
		t.Errorf("unresolved agent leaked its id: %q", got)
	} else if got != "an agent" {
		t.Errorf("unresolved agent = %q, want generic 'an agent'", got)
	}
	// An unresolved partner must not leak its UUID either.
	if got := res.person("ffffffff-0000-0000-0000-000000000000", ""); got != "a member" {
		t.Errorf("unresolved person = %q, want generic 'a member'", got)
	}
	// A row's own name wins (correct even when the resolver didn't see the id).
	if got := res.agent("whatever", "Drafty"); got != "Drafty (agent)" {
		t.Errorf("preferred name should win: %q", got)
	}
}

// ticketAssignee uses the resolver so the assignee column is always a NAME — the
// exact path that produced "10000000 (agent)" before.
func TestTicketAssignee_namesNotIDs(t *testing.T) {
	res := &nameResolver{
		people: map[string]string{"p-1": "priya"},
		agents: map[string]string{"ag-1": "onboarding-guide"},
	}
	cases := []struct {
		name string
		row  map[string]any
		want string
	}{
		{"partner by name", map[string]any{"assignee_partner": "p-1"}, "priya"},
		{"agent by name", map[string]any{"assignee_agent": "ag-1"}, "onboarding-guide (agent)"},
		{"unresolved agent → no id leak", map[string]any{"assignee_agent": "10000000"}, "an agent"},
		{"unassigned", map[string]any{}, ""},
	}
	for _, c := range cases {
		if got := ticketAssignee(c.row, res); got != c.want {
			t.Errorf("%s: ticketAssignee = %q, want %q", c.name, got, c.want)
		}
	}
}
