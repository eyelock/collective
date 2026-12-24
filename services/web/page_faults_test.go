package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Small page faults: names rather than ids, and counts that match their lists.

const (
	pfPartner = "20000000-0000-0000-0000-000000000001"
	pfAgent   = "30000000-0000-0000-0000-000000000001"
)

func TestProjectTasks_assigneesByName(t *testing.T) {
	reg := newFake().on("GET", "/v1/projects/demo", 200, projOverviewJSON)
	reg.on("GET", "/v1/members/names", 200, `{"names":[{"partner_id":"`+pfPartner+`","username":"noor"}]}`)
	reg.on("GET", "/v1/agents", 200, `[{"agent_id":"`+pfAgent+`","name":"site-guide"}]`)
	gw := newFake().on("GET", "/v1/tickets", 200, `[
		{"ticket_id":"t1","title":"One","assignee_partner":"`+pfPartner+`"},
		{"ticket_id":"t2","title":"Two","assignee_agent":"`+pfAgent+`"}]`)
	rec := httptest.NewRecorder()
	newTestServer(t, reg, gw, nil).handleProjectDetail(rec, ctxReq(http.MethodGet, "/projects/demo", "", map[string]string{"slug": "demo"}))
	body := rec.Body.String()
	for _, want := range []string{`<span class="col-pill">partner</span> noor`, `<span class="col-pill">agent</span> site-guide`} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}
	if strings.Contains(body, pfPartner[:8]+"</code>") {
		t.Errorf("assignee still shown as an id")
	}
}

func TestLabelACLSubjects(t *testing.T) {
	rows := []map[string]any{
		{"subject": "partner:" + pfPartner},
		{"subject": "partner:" + pfAgent},
		{"subject": "open"},
		{"after_snapshot": []any{map[string]any{"subject": "partner:" + pfPartner, "level": "full"}}},
	}
	labelACLSubjects(rows, map[string]string{pfPartner: "noor"})
	for i, want := range []string{"noor", "a member", "open"} {
		if got := rows[i]["subject_label"]; got != want {
			t.Errorf("row %d label = %v, want %q", i, got, want)
		}
	}
	if got := rows[3]["after_snapshot"].([]any)[0].(map[string]any)["subject_label"]; got != "noor" {
		t.Errorf("history label = %v, want noor", got)
	}
}

func TestAgentOptions_nameTheOwnerAndSkipTemplates(t *testing.T) {
	reg := newFake().on("GET", "/v1/agents", 200, `[
		{"agent_id":"a1","name":"joke","owner_username":"sam"},
		{"agent_id":"a2","name":"joke","owner_username":"noor"},
		{"agent_id":"a3","name":"guide","owner_scope":"collective"},
		{"agent_id":"a4","name":"joke","is_template":true},
		{"agent_id":"a5","name":"old","hidden_at":"2026-01-01T00:00:00Z"}]`)
	s := newTestServer(t, reg, nil, nil)
	var got []string
	for _, o := range s.agentOptions(ctxReq(http.MethodGet, "/", "", nil).Context(), testSession()) {
		got = append(got, o.Label)
	}
	want := "guide · collective|joke · noor|joke · sam"
	if strings.Join(got, "|") != want {
		t.Errorf("options = %v, want %s", got, want)
	}
}

func TestDirectoryAgentsTotal_countsOnlyListedAgents(t *testing.T) {
	reg := newFake().on("GET", "/v1/agents", 200, `[
		{"agent_id":"a1","name":"joke"},
		{"agent_id":"a2","name":"joke","is_template":true},
		{"agent_id":"a3","name":"old","hidden_at":"2026-01-01T00:00:00Z"}]`)
	n, note := newTestServer(t, reg, nil, nil).directoryAgentsTotal(ctxReq(http.MethodGet, "/", "", nil).Context(), testSession())
	if n != 1 || note != "" {
		t.Errorf("total = %d, note = %q; want 1 and none", n, note)
	}
}

func TestBookingRow_namesTheAsker(t *testing.T) {
	handles := map[string]string{"booker": "sam", "bookee": "noor"}
	row := map[string]any{"booking_id": "b1", "booker_partner_id": "booker", "bookee_partner_id": "bookee"}
	if got := bookingCollab(row, "bookee", handles).Asker; got != "sam" {
		t.Errorf("the booked person sees asker %q, want sam", got)
	}
	if got := bookingCollab(row, "booker", handles).Asker; got != "you" {
		t.Errorf("the asker sees %q, want you", got)
	}
}
