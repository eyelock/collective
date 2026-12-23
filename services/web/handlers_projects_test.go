package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ADR-0072: the registry overview no longer returns tasks/deliverables; tasks
// are gateway tickets fetched separately by handleProjectDetail.
const projOverviewJSON = `{
  "project": {"project_id":"pr1","slug":"demo","display_name":"Demo Project","description":"d","status":"active"},
  "partner_members": [{"partner_id":"p1","username":"sam","display_name":"Sam","role_slug":"project.owner","role_name":"Project Owner"}],
  "agent_members": [{"agent_id":"a1","name":"guide","owner_username":"kai"}]
}`

// projTicketsJSON is the gateway's /v1/tickets?project_id=pr1 response — the
// unified Tasks list for the project (ADR-0072).
const projTicketsJSON = `[{"ticket_id":"t1","title":"Draft timeline","status":"in_progress","lifecycle":"draft","assignee_agent":"a1","project_id":"pr1","project_name":"Demo Project"}]`

func TestHandleProjectDetail(t *testing.T) {
	reg := newFake().on("GET", "/v1/projects/demo", 200, projOverviewJSON)
	// The "Add agent" name-picker (ADR-0073: no UUID box) is sourced from the
	// collective's addressable agents.
	reg.on("GET", "/v1/agents", 200, `[{"agent_id":"a1","name":"guide"}]`)
	gw := newFake().on("GET", "/v1/tickets", 200, projTicketsJSON)
	srv := newTestServer(t, reg, gw, nil)
	rec := httptest.NewRecorder()
	srv.handleProjectDetail(rec, ctxReq(http.MethodGet, "/projects/demo", "", map[string]string{"slug": "demo"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	// Members/agents from the registry overview; the unified Tasks (with its
	// draft badge) come from the gateway tickets read.
	for _, want := range []string{"Demo Project", "Draft timeline", "guide", "draft"} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}
	// The retired Deliverables section must be gone.
	if strings.Contains(body, "Deliverable") {
		t.Errorf("Deliverables section should be removed, body still mentions it")
	}
	// Agent-add is a NAME <select> (no UUID box, ADR-0073): the agent name is an
	// option whose value carries the id.
	if !strings.Contains(body, `name="agent_id"`) {
		t.Errorf("agent-add should be a name <select>, body: %s", body)
	}
	if !strings.Contains(body, `<option value="a1">guide</option>`) {
		t.Errorf("agent-add select should offer the agent by name, body: %s", body)
	}
	if strings.Contains(body, "agent UUID") {
		t.Errorf("agent-add must not be a UUID text box")
	}
}

// Member/agent writes go to the registry (the projects domain owner).
func TestHandleProjectSubResourceWrites(t *testing.T) {
	cases := []struct {
		name, method, target, body, wantPath string
		paths                                map[string]string
		handler                              func(*server) http.HandlerFunc
	}{
		{
			name: "add member", method: http.MethodPost, target: "/projects/demo/members",
			body: "username=noor&role_slug=project.member", wantPath: "/v1/projects/demo/members",
			paths:   map[string]string{"slug": "demo"},
			handler: func(s *server) http.HandlerFunc { return s.handleProjectMemberAdd },
		},
		{
			name: "add agent", method: http.MethodPost, target: "/projects/demo/agents",
			body: "agent_id=10000000-0000-0000-0000-000000000003", wantPath: "/v1/projects/demo/agents",
			paths:   map[string]string{"slug": "demo"},
			handler: func(s *server) http.HandlerFunc { return s.handleProjectAgentAdd },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := newFake().on(http.MethodPost, tc.wantPath, 200, `{"status":"ok"}`)
			srv := newTestServer(t, reg, nil, nil)
			rec := httptest.NewRecorder()
			tc.handler(srv)(rec, ctxReq(tc.method, tc.target, tc.body, tc.paths))
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			if c := reg.lastTo(http.MethodPost, tc.wantPath); c == nil {
				t.Errorf("registry %s not called", tc.wantPath)
			}
		})
	}
}
