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

func TestDirectoryAgents_countAndPagerSkipUnlisted(t *testing.T) {
	reg := newDirQueryFake().
		on("/v1/members/counts", http.StatusOK, `{"partner":0,"associate":0}`).
		onPaged("/v1/agents", http.StatusOK, `[
			{"agent_id":"a1","name":"alpha","owner_username":"sam"},
			{"agent_id":"a2","name":"template","is_template":true},
			{"agent_id":"a3","name":"hidden","hidden_at":"2026-01-01T00:00:00Z"}]`,
			`</v1/agents?offset=3>; rel="next"`, "60").
		on("/v1/agents?offset=3", http.StatusOK, `[
			{"agent_id":"a4","name":"charlie","owner_username":"sam"},
			{"agent_id":"a5","name":"bravo","owner_username":"sam"}]`)
	s := dirTestServer(t, reg)

	for _, c := range []struct {
		query, pager  string
		want, notWant []string
	}{
		{"?filter=agents", "Page 1 of 1", []string{"alpha", "bravo", "charlie"}, []string{"template", "hidden"}},
		{"?filter=agents&limit=2", "Page 1 of 2", []string{"alpha", "bravo"}, []string{"charlie"}},
		{"?filter=agents&limit=2&offset=2", "Page 2 of 2", []string{"charlie"}, []string{"alpha", "bravo"}},
	} {
		body := renderDirectoryOn(t, s, c.query)
		if !strings.Contains(body, c.pager) {
			t.Errorf("%s: missing %q", c.query, c.pager)
		}
		if !strings.Contains(body, `Agents <span class="badge-secondary col-count">3</span>`) {
			t.Errorf("%s: Agents count is not 3", c.query)
		}
		for _, name := range c.want {
			if !strings.Contains(body, "/agents/sam/"+name) {
				t.Errorf("%s: missing %q", c.query, name)
			}
		}
		for _, name := range c.notWant {
			if strings.Contains(body, "/agents/sam/"+name) {
				t.Errorf("%s: should not list %q", c.query, name)
			}
		}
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
