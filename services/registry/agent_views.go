// agent_views.go — what each caller of an agent read is given.
package main

import (
	"context"
	"net/http"

	"github.com/google/uuid"
)

// agentView is the wire shape of an agent. The prompt and runtime address are
// pointers so that a caller who is not given them gets no key at all, rather
// than an empty string that reads as "none set".
type agentView struct {
	Agent
	SystemPrompt *string `json:"system_prompt,omitempty"`
	RuntimeURL   *string `json:"runtime_url,omitempty"`
	// Hosted says the agent runs on a runtime of its owner's, without saying where.
	Hosted bool `json:"hosted"`
}

// accessView is AccessResponse with the agent shaped for the caller.
type accessView struct {
	Agent  agentView      `json:"agent"`
	Access AccessDecision `json:"access"`
	// Manages answers managesAgent. Only the internal read sets it, and only
	// when asked (?editor=1).
	Manages bool `json:"manages,omitempty"`
	// MemberAccess answers memberAccess, for a caller who manages the agent.
	MemberAccess string `json:"member_access,omitempty"`
}

// viewAgent shapes a; withConfig adds the prompt and runtime address.
func viewAgent(a Agent, withConfig bool) agentView {
	v := agentView{Agent: a, Hosted: a.RuntimeURL != ""}
	if withConfig {
		v.SystemPrompt, v.RuntimeURL = &a.SystemPrompt, &a.RuntimeURL
	}
	return v
}

// sharedWithSubject is the one visibility rule of an agent read (ADR-0099): an
// empty subject sees every agent, any other only those shared with it on an
// active project. The arguments are SQL expressions or placeholders, never
// request values.
func sharedWithSubject(collective, agent, subject string) string {
	return "(" + subject + " = '' OR EXISTS (SELECT 1 FROM project_shares ps" +
		" JOIN projects pr ON pr.id = ps.project_id AND pr.status = 'active'" +
		" WHERE ps.collective_id = " + collective + " AND ps.agent_id = " + agent +
		" AND ps.subject = " + subject + "))"
}

// shareSubjectFor is the share subject that scopes the caller's agent reads:
// empty for partner standing (and identity-less service reads). It writes the
// 500 itself and reports false when standing cannot be read.
func (s *server) shareSubjectFor(w http.ResponseWriter, r *http.Request, cid string) (string, bool) {
	caller := callerFromContext(r.Context())
	if _, err := uuid.Parse(caller); err != nil {
		return "", true
	}
	standing, err := s.visibility.Standing(r.Context(), cid, caller)
	if err != nil {
		s.logger.Error("standing check failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "standing check failed"})
		return "", false
	}
	if standing != "partner" {
		return "partner:" + caller, true
	}
	return "", true
}

// agentVisible applies the list's visibility rule to one agent. ok is false
// when the check failed and the response is already written.
func (s *server) agentVisible(w http.ResponseWriter, r *http.Request, cid, agentID string) (visible, ok bool) {
	subject, ok := s.shareSubjectFor(w, r, cid)
	if !ok {
		return false, false
	}
	if subject == "" {
		return true, true
	}
	if err := s.db.QueryRow(r.Context(),
		"SELECT "+sharedWithSubject("$1::uuid", "$2::uuid", "$3::text"), cid, agentID, subject,
	).Scan(&visible); err != nil {
		s.logger.Error("agent visibility check failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "visibility check failed"})
		return false, false
	}
	return visible, true
}

// managesAgent reports whether caller may read the agent's prompt and runtime
// address: a member in partner standing who owns it, or who could change it
// (the PATCH gate: agent:edit on its workspace, or agent:manage_collective for
// a collective-owned agent). Being allowed to ask the agent is not enough, and a
// deactivated owner manages nothing (HasPermission already refuses a deactivated
// member the other way in). Any failed lookup answers no. The gateway gates an agent's evals on the same
// answer (ADR-0177 §7).
func (s *server) managesAgent(ctx context.Context, cid, caller string, a Agent) bool {
	if _, err := uuid.Parse(caller); err != nil {
		return false
	}
	standing, err := s.visibility.Standing(ctx, cid, caller)
	if err != nil {
		s.logger.Error("standing check failed", "err", err)
		return false
	}
	if standing != "partner" {
		return false
	}
	if a.OwnerPartner == caller {
		deactivated, err := s.visibility.Deactivated(ctx, cid, caller)
		if err != nil {
			s.logger.Error("deactivation check failed", "err", err)
			return false
		}
		return !deactivated
	}
	permission, scopeType, scopeID := "agent:manage_collective", ScopeCollective, cid
	if a.OwnerScope != "collective" {
		_, wsID, err := s.workspaces.AgentScope(ctx, cid, a.ID)
		if err != nil {
			s.logger.Error("agent scope lookup failed", "err", err)
			return false
		}
		permission, scopeType, scopeID = "agent:edit", "workspace", wsID
	}
	allowed, err := s.rbac.HasPermission(ctx, cid, caller, permission, scopeType, scopeID)
	if err != nil {
		s.logger.Error("permission check failed", "err", err, "permission", permission)
		return false
	}
	return allowed
}
