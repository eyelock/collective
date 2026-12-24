// handlers_agent_acl.go — htmx-driven ACL editor, preview, and access-test endpoints.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

// uuidRE matches the canonical UUID shape.
var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// PUT /workspaces/{slug}/agents/{id}/acls — htmx-submitted ACL form.
func (s *server) handleAgentACLPut(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	agentID := r.PathValue("id")
	reason := r.FormValue("reason")

	type aclRow struct {
		Subject string `json:"subject"`
		Level   string `json:"level"`
	}
	var acls []aclRow
	subjects := r.Form["subject"]
	levels := r.Form["level"]
	for i := range subjects {
		subj := strings.TrimSpace(subjects[i])
		lvl := strings.TrimSpace(levels[i])
		if subj == "" || lvl == "" {
			continue
		}
		acls = append(acls, aclRow{Subject: subj, Level: lvl})
	}

	byName := s.aclSubjectResolver(r.Context(), sess, agentID)
	var unresolved []string
	for i := range acls {
		norm, ok := normalizeACLSubject(acls[i].Subject, byName)
		if !ok {
			unresolved = append(unresolved, acls[i].Subject)
			continue
		}
		acls[i].Subject = norm
	}
	if len(unresolved) > 0 {
		s.renderAgentACLPanels(w, r, sess, agentID, "Unknown member: "+strings.Join(unresolved, ", ")+
			". Use a collective member's username (e.g. sam), open, or collective.")
		return
	}

	body, _ := json.Marshal(map[string]any{"acls": acls, "reason": reason})
	resp, status, err := s.registryCall(r.Context(), sess, http.MethodPut,
		"/v1/agents/"+agentID+"/acls", body)
	if err != nil {
		s.renderAgentACLPanels(w, r, sess, agentID, "Couldn't reach the registry — your change wasn't saved.")
		return
	}
	if status >= 300 {
		s.renderAgentACLPanels(w, r, sess, agentID, aclErrorReason(resp, "The collective refused the ACL change."))
		return
	}

	s.renderAgentACLPanels(w, r, sess, agentID, "")
}

func (s *server) handleAgentACLPreview(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	agentID := r.PathValue("id")
	type aclRow struct {
		Subject string `json:"subject"`
		Level   string `json:"level"`
	}
	var acls []aclRow
	byName := s.aclSubjectResolver(r.Context(), sess, agentID)
	subjects := r.Form["subject"]
	levels := r.Form["level"]
	for i := range subjects {
		subj := strings.TrimSpace(subjects[i])
		lvl := strings.TrimSpace(levels[i])
		if subj == "" || lvl == "" {
			continue
		}
		norm, ok := normalizeACLSubject(subj, byName)
		if !ok {
			continue
		}
		acls = append(acls, aclRow{Subject: norm, Level: lvl})
	}
	body, _ := json.Marshal(map[string]any{"acls": acls})
	resp, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/agents/"+agentID+"/acls/preview", body)
	if err != nil || status != http.StatusOK {
		http.Error(w, fmt.Sprintf("preview failed (status %d)", status), http.StatusBadGateway)
		return
	}
	var parsed map[string]any
	_ = json.Unmarshal(resp, &parsed)
	rows := []map[string]any{}
	if d, ok := parsed["diff"].([]any); ok {
		for _, r := range d {
			if rr, ok := r.(map[string]any); ok {
				rows = append(rows, rr)
			}
		}
	}
	s.renderFragment(w, "fragment_preview", map[string]any{"Rows": rows})
}

func (s *server) handleAccessTest(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	agentID := r.PathValue("id")
	caller := r.FormValue("caller_username")
	body, _ := json.Marshal(map[string]any{"caller_username": caller})
	resp, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/agents/"+agentID+"/access/test", body)
	if err != nil || status != http.StatusOK {
		http.Error(w, fmt.Sprintf("access test failed (status %d)", status), http.StatusBadGateway)
		return
	}
	var parsed map[string]any
	_ = json.Unmarshal(resp, &parsed)
	s.renderFragment(w, "fragment_access_test", parsed)
}

// renderAgentACLPanels returns the htmx fragment for the three live panels.
func (s *server) renderAgentACLPanels(w http.ResponseWriter, r *http.Request, sess *session, agentID, errMsg string) {
	data := map[string]any{"AgentID": agentID, "Error": errMsg}
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/agents/"+agentID+"/acls"); err == nil {
		data["ACLs"] = listFromMap(resp, "acls")
	}
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/agents/"+agentID+"/acls/effective"); err == nil {
		data["Effective"] = listFromMap(resp, "effective")
	}
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/agents/"+agentID+"/acls/history"); err == nil {
		data["History"] = listFromMap(resp, "history")
	}
	handles := s.memberHandles(r.Context(), sess)
	for _, key := range []string{"ACLs", "History"} {
		if rows, ok := data[key].([]map[string]any); ok {
			labelACLSubjects(rows, handles)
		}
	}
	s.renderFragment(w, "fragment_acl_panels", data)
}

// aclSubjectResolver builds a lower-cased username → partner_id map from the
// agent's effective-access list.
func (s *server) aclSubjectResolver(ctx context.Context, sess *session, agentID string) map[string]string {
	m := map[string]string{}
	resp, err := s.registryGetJSON(ctx, sess, "/v1/agents/"+agentID+"/acls/effective")
	if err != nil {
		return m
	}
	for _, row := range listFromMap(resp, "effective") {
		username, _ := row["username"].(string)
		pid, _ := row["partner_id"].(string)
		if username != "" && pid != "" {
			m[strings.ToLower(username)] = pid
		}
	}
	return m
}

// normalizeACLSubject rewrites one raw subject into the canonical form the
// registry validates: "open", "collective", or "partner:<uuid>".
func normalizeACLSubject(raw string, byName map[string]string) (string, bool) {
	switch raw {
	case "open", "collective":
		return raw, true
	}
	candidate := strings.TrimPrefix(raw, "partner:")
	if uuidRE.MatchString(candidate) {
		return "partner:" + candidate, true
	}
	if id, ok := byName[strings.ToLower(candidate)]; ok {
		return "partner:" + id, true
	}
	return raw, false
}

// aclErrorReason extracts the registry's {"reason": …} message.
func aclErrorReason(body []byte, fallback string) string {
	var env struct {
		Reason string `json:"reason"`
	}
	if json.Unmarshal(body, &env) == nil && strings.TrimSpace(env.Reason) != "" {
		return env.Reason
	}
	return fallback
}
