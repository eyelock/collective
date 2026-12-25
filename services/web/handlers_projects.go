// Collaboration projects — Phase 3 #3 (FR23/FR48/FR49/FR50), unified Tasks (ADR-0072).
//
//	GET  /projects/{slug}          — overview: members, agents, tasks (read-only;
//	                                 viewing also lives at /collab/project/{slug}).
//	POST /projects/{slug}/members  — add a Partner member (FR48).
//	POST /projects/{slug}/agents   — admit an agent member (FR49).
//
// The list + create + dedicated task forms were removed in pass C (Home +
// /collab/project/* + /start cover them). This detail page is KEPT solely
// because it is the only home for project member-add and agent-add — those edits
// have no new-IA equivalent yet (ADR-0073 open thread: "contexts over one
// stream"). Membership/agent reads+writes go to the registry (the projects
// domain owner); tasks shown here are gateway-owned tickets (ADR-0072), opened
// via /collab/task/*.
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

type ProjectDetailPage struct {
	basePage
	Project        map[string]any
	PartnerMembers []map[string]any
	AgentMembers   []map[string]any
	// Tasks are the unified gateway tickets scoped to this project (ADR-0072).
	// The old registry project_tasks/deliverables sections are retired. Read-only
	// here — each row links out to /collab/task/* for status changes + comments.
	Tasks     []map[string]any
	ProjectID string // project UUID, for the per-project task links
	// AgentOptions backs the "Add agent" NAME <select> (ADR-0073: no UUID box).
	// Option label = agent name, value = agent_id. Sourced from the collective's
	// addressable agents (the same loader the create forms use).
	AgentOptions []NameOption
	// MemberOptions backs the "Add member" NAME <select> — option value = username
	// (the registry member endpoint keys on it), so it's a name picker like the
	// agent select, not a free-typed handle.
	MemberOptions []NameOption
	// Shares are the live agent shares in this project (ADR-0077 §3), resolved to
	// agent NAME + member username for the per-member share controls.
	Shares []map[string]any
	// MyAgentOptions backs the per-member "Share an agent" NAME <select> — only
	// the caller's OWN agents (the registry enforces caller-owns-agent).
	MyAgentOptions []NameOption
	Error          string
}

// GET /projects/{slug}
func (s *server) handleProjectDetail(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	page := ProjectDetailPage{
		basePage: basePage{Title: "Project", Me: sess, Section: "projects"},
	}

	resp, err := s.registryGetJSON(r.Context(), sess, "/v1/projects/"+url.PathEscape(slug))
	if err != nil {
		page.Error = "project fetch failed: " + err.Error()
		s.render(w, "project_detail.html", page)
		return
	}
	if proj, ok := resp["project"].(map[string]any); ok {
		page.Project = proj
		if name, _ := proj["display_name"].(string); name != "" {
			page.Title = name
		}
	}
	page.PartnerMembers = listFromMap(resp, "partner_members")
	page.AgentMembers = listFromMap(resp, "agent_members")
	// Agent name-picker for the "Add agent" form (no UUID box). Best-effort: a
	// failed source yields an empty select with just its "—" placeholder.
	page.AgentOptions = s.agentOptions(r.Context(), sess)
	// Member name-picker for the "Add member" form (no free-typed handle).
	page.MemberOptions = s.memberUsernameOptions(r.Context(), sess)
	// Live agent shares (ADR-0077 §3) + the caller's own agents for the per-member
	// share picker. Best-effort: a failed read degrades to no share controls.
	if sresp, err := s.registryGetJSON(r.Context(), sess, "/v1/projects/"+url.PathEscape(slug)+"/shares"); err == nil {
		page.Shares = listFromMap(sresp, "shares")
	}
	page.MyAgentOptions = s.myAgentOptions(r.Context(), sess)
	// Tasks for this project are gateway-owned tickets (ADR-0072). The registry
	// overview no longer returns project_tasks/deliverables. Best-effort read —
	// a failed fetch degrades to an empty Tasks section, not a page error.
	if pid, _ := page.Project["project_id"].(string); pid != "" {
		page.ProjectID = pid
		if rows, err := s.gatewayListAll(r.Context(), sess, "/v1/tickets?project_id="+url.QueryEscape(pid)); err == nil {
			page.Tasks = rows
			res := s.newResolver(r.Context(), sess)
			for _, t := range page.Tasks {
				if id := str(t["assignee_agent"]); id != "" {
					t["assignee_name"] = res.agents[id]
				} else if id := str(t["assignee_partner"]); id != "" {
					t["assignee_name"] = res.people[id]
				}
			}
		}
	}
	s.render(w, "project_detail.html", page)
}

// projectWrite is the shared POST→registry→redirect-to-detail path for the
// project sub-resource forms (members, agents, tasks, deliverables).
func (s *server) projectWrite(w http.ResponseWriter, r *http.Request, slug, subPath string, payload any) {
	sess := sessionFrom(r.Context())
	body, _ := json.Marshal(payload)
	_, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/projects/"+url.PathEscape(slug)+subPath, body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if status != http.StatusOK {
		http.Error(w, fmt.Sprintf("request failed (status %d)", status), status)
		return
	}
	http.Redirect(w, r, "/projects/"+url.PathEscape(slug), http.StatusSeeOther)
}

// POST /projects/{slug}/members
func (s *server) handleProjectMemberAdd(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	slug := r.PathValue("slug")
	username := strings.TrimSpace(r.FormValue("username"))
	role := r.FormValue("role_slug")
	if role == "" {
		role = "project.member"
	}
	if username == "" {
		http.Error(w, "username is required", http.StatusBadRequest)
		return
	}
	s.projectWrite(w, r, slug, "/members", map[string]string{"username": username, "role_slug": role})
}

// POST /projects/{slug}/agents
func (s *server) handleProjectAgentAdd(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	slug := r.PathValue("slug")
	agentID := strings.TrimSpace(r.FormValue("agent_id"))
	if agentID == "" {
		http.Error(w, "agent_id is required", http.StatusBadRequest)
		return
	}
	s.projectWrite(w, r, slug, "/agents", map[string]string{"agent_id": agentID})
}

// POST /projects/{slug}/shares — share one of MY agents with a project member
// (ADR-0077 §3). The level is the existing bounded/full ACL UX; the registry
// enforces caller-owns-agent + subject-is-member. The grant lapses when the
// project is archived.
func (s *server) handleProjectShareCreate(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	slug := r.PathValue("slug")
	agentID := strings.TrimSpace(r.FormValue("agent_id"))
	member := strings.TrimSpace(r.FormValue("member_username"))
	if agentID == "" || member == "" {
		http.Error(w, "agent and member are required", http.StatusBadRequest)
		return
	}
	s.projectWrite(w, r, slug, "/shares", map[string]string{
		"agent_id":        agentID,
		"member_username": member,
		"level":           r.FormValue("level"),
	})
}

// POST /projects/{slug}/shares/revoke — revoke one agent share. The registry's
// DELETE on the shares collection takes the (agent, member) in the body.
func (s *server) handleProjectShareRevoke(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_ = r.ParseForm()
	slug := r.PathValue("slug")
	body, _ := json.Marshal(map[string]string{
		"agent_id":        strings.TrimSpace(r.FormValue("agent_id")),
		"member_username": strings.TrimSpace(r.FormValue("member_username")),
	})
	_, status, err := s.registryCall(r.Context(), sess, http.MethodDelete,
		"/v1/projects/"+url.PathEscape(slug)+"/shares", body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if status != http.StatusOK {
		http.Error(w, fmt.Sprintf("revoke failed (status %d)", status), status)
		return
	}
	http.Redirect(w, r, "/projects/"+url.PathEscape(slug), http.StatusSeeOther)
}
