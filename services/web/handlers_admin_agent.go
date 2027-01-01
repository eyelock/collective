// handlers_admin_agent.go — the collective-agent management surface ADR-0094 §4
// promised (and ADR-0095's template-editing home).
//
//	GET /admin/agents/{id} — detail/edit for a COLLECTIVE-owned agent. The
//	workspace agent page can't serve it (no workspace home), so the admin
//	console gets its own: description / system-prompt / runtime editors, the
//	shared ACL panel, and withdraw. Templates carry a "future copies only" note.
//
// Authz follows the ADR-0091 contract exactly: the management affordances
// render behind the IsCollectiveAdmin DISPLAY HINT only; the registry enforces
// agent:manage_collective on every write. Web adds no authz of its own.
//
// A partner-owned agent 404s here — its home is the owner's workspace page
// (and the workspace page 404s a collective agent, the mirror guard).
package main

import (
	"encoding/json"
	"net/http"
)

type AdminAgentPage struct {
	basePage
	AgentID   string
	Agent     map[string]any
	ACLs      []map[string]any
	Effective []map[string]any
	History   []map[string]any
	Members   []map[string]any // ACL subject picker — members by NAME, never a UUID
	// CanEval shows the Evals section: the caller can edit the agent (ADR-0177).
	CanEval bool
	Error   string
}

func (s *server) handleAdminAgentDetail(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	agentID := r.PathValue("id")
	page := AdminAgentPage{
		basePage: basePage{Title: "Collective agent", Me: sess, Section: "admin"},
		AgentID:  agentID,
	}

	agent, err := s.registryGetJSON(r.Context(), sess, "/v1/agents/"+agentID)
	if err != nil || str(agent["owner_scope"]) != "collective" {
		// Missing OR partner-owned → 404. A partner agent has its owner's
		// workspace page; this route serves collective agents only.
		page.Error = "no collective agent with that id"
		s.renderStatus(w, "admin_agent_detail.html", http.StatusNotFound, page)
		return
	}
	page.Agent = agent
	page.Title = str(agent["name"]) + " — collective agent"

	pidToUser := map[string]string{}
	if members, err := s.allMembers(r.Context(), sess); err == nil {
		page.Members = members
		for _, m := range page.Members {
			if u, _ := m["username"].(string); u != "" {
				if pid, _ := m["partner_id"].(string); pid != "" {
					pidToUser[pid] = u
				}
			}
		}
	}

	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/agents/"+agentID+"/acls"); err == nil {
		for _, aa := range listFromMap(resp, "acls") {
			aa["subject_display"] = aclSubjectDisplay(aa["subject"], pidToUser)
			page.ACLs = append(page.ACLs, aa)
		}
	}
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/agents/"+agentID+"/acls/effective"); err == nil {
		page.Effective = listFromMap(resp, "effective")
	}
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/agents/"+agentID+"/acls/history"); err == nil {
		page.History = listFromMap(resp, "history")
	}

	handles := s.memberHandles(r.Context(), sess)
	labelACLSubjects(page.ACLs, handles)
	labelACLSubjects(page.History, handles)

	if page.Agent["withdrawn_at"] == nil {
		page.CanEval = s.canEditAgentEvals(r, sess, agentID)
	}

	s.render(w, "admin_agent_detail.html", page)
}

// adminAgentPatch forwards one PATCH-able field to the registry and PRGs back
// to the admin agent page. The registry's 403 (not a collective admin) flows
// through as the error body — web never pre-judges (ADR-0091).
func (s *server) adminAgentPatch(w http.ResponseWriter, r *http.Request, field, value string) {
	sess := sessionFrom(r.Context())
	agentID := r.PathValue("id")
	body, _ := json.Marshal(map[string]any{field: value})
	resp, status, err := s.registryCall(r.Context(), sess, http.MethodPatch, "/v1/agents/"+agentID, body)
	if err != nil {
		http.Error(w, "couldn't reach the registry — your change wasn't saved", http.StatusBadGateway)
		return
	}
	if status >= 300 {
		http.Error(w, aclErrorReason(resp, "the collective refused the change"), status)
		return
	}
	http.Redirect(w, r, "/admin/agents/"+agentID, http.StatusSeeOther)
}

func (s *server) handleAdminAgentSystemPrompt(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	s.adminAgentPatch(w, r, "system_prompt", r.FormValue("system_prompt"))
}

func (s *server) handleAdminAgentDescription(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	s.adminAgentPatch(w, r, "description", r.FormValue("description"))
}

func (s *server) handleAdminAgentRuntime(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	agentID := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	body, _ := json.Marshal(map[string]any{"runtime_url": r.FormValue("runtime_url")})
	resp, status, err := s.registryCall(r.Context(), sess, http.MethodPut,
		"/v1/agents/"+agentID+"/runtime", body)
	if err != nil {
		http.Error(w, "couldn't reach the registry — your change wasn't saved", http.StatusBadGateway)
		return
	}
	if status >= 300 {
		http.Error(w, aclErrorReason(resp, "the collective refused the runtime change"), status)
		return
	}
	http.Redirect(w, r, "/admin/agents/"+agentID, http.StatusSeeOther)
}

func (s *server) handleAdminAgentWithdraw(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	agentID := r.PathValue("id")
	resp, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/agents/"+agentID+"/withdraw", nil)
	if err != nil {
		http.Error(w, "couldn't reach the registry — the agent wasn't withdrawn", http.StatusBadGateway)
		return
	}
	if status != http.StatusOK && status != http.StatusConflict {
		http.Error(w, aclErrorReason(resp, "the collective refused the withdrawal"), status)
		return
	}
	// Withdrawn agents leave /v1/agents/{id}, so back to the console, not the page.
	http.Redirect(w, r, "/admin#agents-collective", http.StatusSeeOther)
}
