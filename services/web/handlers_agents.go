// Agents list + detail pages, plus review/question/consultancy actions from
// the agent detail page. ACL editor helpers live in handlers_agent_acl.go.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/eyelock/collective/libs/svcclient"
)

func (s *server) handleAgentsList(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	page := AgentsListPage{
		basePage: basePage{Title: slug + " — agents", Me: sess, Section: "agents"},
		Slug:     slug,
	}
	agents, err := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)+"/agents")
	if err != nil {
		page.Error = "agents fetch failed: " + err.Error()
		s.render(w, "agents_list.html", page)
		return
	}
	if a, ok := agents["agents"].([]any); ok {
		for _, row := range a {
			if aa, ok := row.(map[string]any); ok {
				page.Agents = append(page.Agents, aa)
			}
		}
	}
	s.render(w, "agents_list.html", page)
}

func (s *server) handleAgentDetail(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	agentID := r.PathValue("id")
	page := AgentDetailPage{
		basePage: basePage{Title: "agent detail", Me: sess, Section: "agents"},
		Slug:     slug,
		AgentID:  agentID,
		Notice:   s.pageMessage(w, r, "notice"),
	}

	agents, _ := s.registryGetJSON(r.Context(), sess, "/v1/workspaces/"+url.PathEscape(slug)+"/agents")
	if a, ok := agents["agents"].([]any); ok {
		for _, row := range a {
			if aa, ok := row.(map[string]any); ok {
				if aa["agent_id"] == agentID {
					page.Agent = aa
					break
				}
			}
		}
	}
	if page.Agent == nil {
		// No member holds a role on the workspace of an agent the collective
		// owns, so it is in no listing they can read. Whoever may use it gets
		// the read-only page; it is managed at /admin/agents/{id} (ADR-0094).
		if agent := s.usableCollectiveAgent(r.Context(), sess, agentID); agent != nil {
			page.Agent = agent
			page.Title = str(agent["name"])
			s.render(w, "agent_collective.html", page)
			return
		}
		page.Error = "agent not found in this workspace"
		s.renderStatus(w, "agent_detail.html", http.StatusNotFound, page)
		return
	}
	page.CollectiveOwned = str(page.Agent["owner_scope"]) == "collective"
	if model, _ := page.Agent["preferred_model"].(string); model != "" {
		vendor, _ := page.Agent["preferred_vendor"].(string)
		page.PreferredModelDisplay, page.PreferredModelRetired, page.PreferredModelReplacement =
			s.resolvePreferredModel(r.Context(), sess, vendor, model)
	}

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
	page.Partners = page.Members

	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/agents/"+agentID+"/acls"); err == nil {
		if acls, ok := resp["acls"].([]any); ok {
			for _, row := range acls {
				if aa, ok := row.(map[string]any); ok {
					aa["subject_display"] = aclSubjectDisplay(aa["subject"], pidToUser)
					page.ACLs = append(page.ACLs, aa)
				}
			}
		}
	}
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/agents/"+agentID+"/acls/effective"); err == nil {
		if eff, ok := resp["effective"].([]any); ok {
			for _, row := range eff {
				if aa, ok := row.(map[string]any); ok {
					page.Effective = append(page.Effective, aa)
				}
			}
		}
	}
	if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/agents/"+agentID+"/acls/history"); err == nil {
		page.History = append(page.History, listFromMap(resp, "history")...)
	}

	handles := s.memberHandles(r.Context(), sess)
	labelACLSubjects(page.ACLs, handles)
	labelACLSubjects(page.History, handles)

	if resp, err := s.gatewayGetJSON(r.Context(), sess, "/v1/agents/"+agentID+"/safeguards"); err == nil {
		page.Safeguards = resp
	}

	if owner, _ := page.Agent["owner_username"].(string); owner != "" && owner == sess.Username {
		page.OwnsAgent = true
		// The vendor/model picker is owner-only (ADR-0119). Best-effort.
		page.Models = s.fetchLLMModels(r.Context(), sess)
	}

	// Promote affordance (ADR-0109): an owner may nominate their agent for
	// collective ownership — unless a collective agent of this name already
	// exists (a per-partner template copy, ADR-0095, is already represented).
	// Default true; the registry is the authoritative guard, so a failed lookup
	// just leaves the affordance and lets the nominate 409 explain.
	page.CanPromote = true
	if page.OwnsAgent {
		name, _ := page.Agent["name"].(string)
		if name != "" && s.collectiveAgentExists(r.Context(), sess, name) {
			page.CanPromote = false
		}
		// Remember a nomination already in flight — the Promote tab shows "under
		// review" rather than re-offering the form. Best-effort.
		if resp, err := s.registryGetJSON(r.Context(), sess, "/v1/agents/"+agentID+"/ownership-transfers"); err == nil {
			if nom, ok := resp["nomination"].(map[string]any); ok {
				page.PendingNomination = nom
			}
		}
		// Private = no open/collective ACL row (#257). The Promote form then asks
		// the owner to confirm exposure before offering a private agent up. Mirrors
		// the registry guard; the registry stays authoritative.
		page.AgentIsPrivate = aclsArePrivate(page.ACLs)
		// Scheduling front desk state (ADR-0162 S5) — best-effort, a failed read
		// just leaves the indicator off rather than erroring the whole page.
		if resp, err := s.gatewayGetJSON(r.Context(), sess, "/v1/schedule/agent-grant"); err == nil {
			page.IsScheduleFrontDesk = resp["agent_id"] == agentID
		}
	}

	// Tasks this agent owns (ADR-0072 Ring 1). Best-effort — a failed read just
	// leaves the section empty, never breaks the page.
	if rows, err := s.gatewayListAll(r.Context(), sess,
		"/v1/tickets?assignee_agent="+url.QueryEscape(agentID)); err == nil {
		page.OwnedTasks = rows
	}

	// Usage rollup scoped to THIS agent (FR73). Same meter read the /activity
	// page uses, filtered to agent_id. Best-effort — a failed read renders the
	// "No activity yet" empty state.
	uq := url.Values{"agent": []string{agentID}, "collective_id": []string{sess.CollectiveID}}
	if body, _, err := s.meterCall(r.Context(), http.MethodGet, "/v1/usage?"+uq.Encode(),
		nil, svcclient.Identity{Bearer: sess.AccessToken}); err == nil {
		var parsed map[string]any
		_ = json.Unmarshal(body, &parsed)
		page.Usage = listFromMap(parsed, "results")
	}

	if page.Agent["withdrawn_at"] == nil {
		page.CanEval = s.canEditAgentEvals(r, sess, agentID)
	}

	s.render(w, "agent_detail.html", page)
}

// usableCollectiveAgent returns the agent when the collective owns it and the
// registry's access check lets the caller use it, else nil. A failed check is
// nil too.
func (s *server) usableCollectiveAgent(ctx context.Context, sess *session, agentID string) map[string]any {
	resp, err := s.registryGetJSON(ctx, sess, "/v1/agents/"+url.PathEscape(agentID)+"/access")
	if err != nil {
		return nil
	}
	agent, _ := resp["agent"].(map[string]any)
	access, _ := resp["access"].(map[string]any)
	if allowed, _ := access["allowed"].(bool); !allowed || str(agent["owner_scope"]) != "collective" {
		return nil
	}
	return agent
}

// aclsArePrivate reports whether an agent's ACL rows confer no collective-wide
// reach — no "open" or "collective" subject (#257). Mirrors the registry's
// agentIsPrivate; the registry remains the authoritative guard, this only drives
// the Promote form's exposure confirmation.
func aclsArePrivate(acls []map[string]any) bool {
	for _, a := range acls {
		if subj, _ := a["subject"].(string); subj == "open" || subj == "collective" {
			return false
		}
	}
	return true
}

func (s *server) handleAgentRuntimePut(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	agentID := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	runtimeURL := strings.TrimSpace(r.FormValue("runtime_url"))
	body, _ := json.Marshal(map[string]any{"runtime_url": runtimeURL})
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
	http.Redirect(w, r, "/workspace/agents/"+agentID, http.StatusSeeOther)
}

func (s *server) handleAgentSystemPromptPatch(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	agentID := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	prompt := r.FormValue("system_prompt")
	body, _ := json.Marshal(map[string]any{"system_prompt": prompt})
	resp, status, err := s.registryCall(r.Context(), sess, http.MethodPatch,
		"/v1/agents/"+agentID, body)
	if err != nil {
		http.Error(w, "couldn't reach the registry — your change wasn't saved", http.StatusBadGateway)
		return
	}
	if status >= 300 {
		http.Error(w, aclErrorReason(resp, "the collective refused the system prompt change"), status)
		return
	}
	http.Redirect(w, r, "/workspace/agents/"+agentID, http.StatusSeeOther)
}

// handleAgentDescriptionPatch — the partner-side twin of the admin page's
// description editor (ADR-0095: the copy is theirs — full CRUD). Same
// registry PATCH, agent:edit-gated there.
func (s *server) handleAgentDescriptionPatch(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	agentID := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	body, _ := json.Marshal(map[string]any{"description": r.FormValue("description")})
	resp, status, err := s.registryCall(r.Context(), sess, http.MethodPatch,
		"/v1/agents/"+agentID, body)
	if err != nil {
		http.Error(w, "couldn't reach the registry — your change wasn't saved", http.StatusBadGateway)
		return
	}
	if status >= 300 {
		http.Error(w, aclErrorReason(resp, "the collective refused the description change"), status)
		return
	}
	http.Redirect(w, r, "/workspace/agents/"+agentID, http.StatusSeeOther)
}

// aclSubjectDisplay maps a stored ACL subject to what the picker should preselect.
func aclSubjectDisplay(subject any, pidToUser map[string]string) string {
	s, _ := subject.(string)
	switch s {
	case "open", "collective":
		return s
	}
	if pid := strings.TrimPrefix(s, "partner:"); pid != s {
		if u, ok := pidToUser[pid]; ok {
			return u
		}
	}
	return s
}

// memberHandles maps partner_id to handle over every member the caller has
// dealt with, so a past member still reads by name.
func (s *server) memberHandles(ctx context.Context, sess *session) map[string]string {
	handles := map[string]string{}
	if resp, err := s.registryGetJSON(ctx, sess, "/v1/members/names"); err == nil {
		for _, m := range listFromMap(resp, "names") {
			if id := str(m["partner_id"]); id != "" {
				handles[id] = firstNonEmpty(str(m["username"]), str(m["display_name"]))
			}
		}
	}
	return handles
}

// labelACLSubjects adds subject_label, the name to show, to ACL rows and to the
// rows inside each history entry's snapshots. A raw partner id is never shown.
func labelACLSubjects(rows []map[string]any, handles map[string]string) {
	label := func(row map[string]any) {
		pid, ok := strings.CutPrefix(str(row["subject"]), "partner:")
		if !ok {
			row["subject_label"] = str(row["subject"])
			return
		}
		row["subject_label"] = firstNonEmpty(handles[pid], "a member")
	}
	for _, row := range rows {
		if _, ok := row["subject"]; ok {
			label(row)
		}
		for _, key := range []string{"before_snapshot", "after_snapshot"} {
			snap, _ := row[key].([]any)
			for _, entry := range snap {
				if m, ok := entry.(map[string]any); ok {
					label(m)
				}
			}
		}
	}
}

// handleStartReview submits a review-engagement-level interact through the gateway.
func (s *server) handleStartReview(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	agentID := r.PathValue("id")
	topic := strings.TrimSpace(r.FormValue("topic"))
	text := strings.TrimSpace(r.FormValue("text"))
	if topic == "" || text == "" {
		http.Error(w, "topic and text are required", http.StatusBadRequest)
		return
	}
	body, _ := json.Marshal(map[string]any{
		"agent_id":         agentID,
		"engagement_level": "review",
		"payload":          map[string]any{"topic": topic, "text": text},
	})
	respBody, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/interactions", body)
	if status == http.StatusConflict {
		http.Error(w, aclErrorReason(respBody, "The review wasn't opened."), status)
		return
	}
	if err != nil || status != http.StatusOK {
		http.Error(w, fmt.Sprintf("start review failed (status %d): %v", status, err), http.StatusBadGateway)
		return
	}
	var parsed map[string]any
	_ = json.Unmarshal(respBody, &parsed)
	threadID, _ := parsed["thread_id"].(string)
	if threadID == "" {
		http.Error(w, "no thread_id in response", http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, "/reviews/"+threadID, http.StatusSeeOther)
}

// handleConsultancyIntent submits a "I'd want consultancy here" gesture.
func (s *server) handleConsultancyIntent(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	agentID := r.PathValue("id")
	useCase := strings.TrimSpace(r.FormValue("use_case"))
	value := strings.TrimSpace(r.FormValue("expected_value"))
	if useCase == "" {
		http.Error(w, "use_case required", http.StatusBadRequest)
		return
	}
	body, _ := json.Marshal(map[string]any{
		"agent_id":       agentID,
		"use_case":       useCase,
		"expected_value": value,
	})
	_, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/consultancies", body)
	if err != nil || status != http.StatusOK {
		http.Error(w, fmt.Sprintf("intent capture failed (status %d): %v", status, err), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "text/html")
	_, _ = w.Write([]byte(`<article class="col-ok"><p>Thanks — we've captured your interest in consultancy on this agent. Phase 3 will follow up.</p></article>`))
}

// handleAskQuestion submits a question via the gateway.
func (s *server) handleAskQuestion(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	agentID := r.PathValue("id")
	question := strings.TrimSpace(r.FormValue("question"))
	if question == "" {
		http.Error(w, "question is required", http.StatusBadRequest)
		return
	}
	body, _ := json.Marshal(map[string]any{
		"agent_id":         agentID,
		"engagement_level": "question",
		"payload":          map[string]any{"question": question},
	})
	respBody, status, err := s.gatewayCall(r.Context(), sess, http.MethodPost, "/v1/interactions", body)
	if status == http.StatusConflict {
		http.Error(w, aclErrorReason(respBody, "The question wasn't sent."), status)
		return
	}
	if err != nil || status != http.StatusOK {
		http.Error(w, fmt.Sprintf("ask failed (status %d): %v", status, err), http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, "/notifications", http.StatusSeeOther)
}

// handleCreateAgentForm accepts the workspace-overview quick-create form.
func (s *server) handleCreateAgentForm(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	body, _ := json.Marshal(map[string]any{
		"name":           strings.TrimSpace(r.FormValue("name")),
		"description":    r.FormValue("description"),
		"classification": "assistant",
		"system_prompt":  r.FormValue("system_prompt"),
		"response_field": "answer",
	})
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/workspaces/"+url.PathEscape(slug)+"/agents", body)
	if err != nil || status != http.StatusOK {
		http.Error(w, fmt.Sprintf("agent create failed (status %d): %v", status, err), http.StatusBadGateway)
		return
	}
	var parsed map[string]any
	_ = json.Unmarshal(respBody, &parsed)
	agentID, _ := parsed["agent_id"].(string)
	if agentID == "" {
		http.Redirect(w, r, "/workspace/agents", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/workspace/agents/"+agentID, http.StatusSeeOther)
}

// handleWithdrawAgent submits a withdrawal request to the registry.
func (s *server) handleWithdrawAgent(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	agentID := r.PathValue("id")
	_, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/agents/"+agentID+"/withdraw", nil)
	if err != nil || (status != http.StatusOK && status != http.StatusConflict) {
		http.Error(w, fmt.Sprintf("withdrawal failed (status %d): %v", status, err), http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, "/workspace/agents/"+agentID, http.StatusSeeOther)
}

// handleHideAgent / handleUnhideAgent toggle the ADR-0095 soft-hide on the
// caller's copy. Hide ≠ delete: the agent drops from /me, Discover, and the
// Directory but stays fully editable (and restorable) right here.
func (s *server) handleHideAgent(w http.ResponseWriter, r *http.Request) {
	s.agentHideAction(w, r, "hide")
}

func (s *server) handleUnhideAgent(w http.ResponseWriter, r *http.Request) {
	s.agentHideAction(w, r, "unhide")
}

func (s *server) agentHideAction(w http.ResponseWriter, r *http.Request, action string) {
	sess := sessionFrom(r.Context())
	agentID := r.PathValue("id")
	resp, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/agents/"+agentID+"/"+action, nil)
	if err != nil {
		http.Error(w, "couldn't reach the registry — your change wasn't saved", http.StatusBadGateway)
		return
	}
	if status >= 300 {
		http.Error(w, aclErrorReason(resp, "the collective refused the visibility change"), status)
		return
	}
	http.Redirect(w, r, "/workspace/agents/"+agentID, http.StatusSeeOther)
}

// handleAgentScheduleGrantSet / Unset toggle the schedule front-desk
// designation (ADR-0162 S5) — the gateway (not the registry) owns this write
// since agents.schedule_grant is schedule-domain metadata, atomically
// ownership-checked there.
func (s *server) handleAgentScheduleGrantSet(w http.ResponseWriter, r *http.Request) {
	s.agentScheduleGrantAction(w, r, true)
}

func (s *server) handleAgentScheduleGrantUnset(w http.ResponseWriter, r *http.Request) {
	s.agentScheduleGrantAction(w, r, false)
}

func (s *server) agentScheduleGrantAction(w http.ResponseWriter, r *http.Request, granted bool) {
	sess := sessionFrom(r.Context())
	agentID := r.PathValue("id")
	body, _ := json.Marshal(map[string]bool{"granted": granted})
	resp, status, err := s.gatewayCall(r.Context(), sess, http.MethodPut, "/v1/agents/"+agentID+"/schedule-grant", body)
	if err != nil {
		http.Error(w, "couldn't reach the collective — your change wasn't saved", http.StatusBadGateway)
		return
	}
	if status >= 300 {
		http.Error(w, aclErrorReason(resp, "the collective refused that change"), status)
		return
	}
	http.Redirect(w, r, "/workspace/agents/"+agentID, http.StatusSeeOther)
}

// collectiveAgentExists reports whether a collective-owned agent of the given
// name exists in the caller's collective (ADR-0109/0095). Used to suppress the
// Promote affordance on a per-partner template copy. Best-effort: a failed read
// returns false (the registry still enforces the guard on nominate).
func (s *server) collectiveAgentExists(ctx context.Context, sess *session, name string) bool {
	q := url.Values{"q": []string{name}, "limit": []string{"100"}}
	rows, _, err := s.registryGetArray(ctx, sess, "/v1/agents?"+q.Encode())
	if err != nil {
		return false
	}
	for _, a := range rows {
		if str(a["name"]) == name && str(a["owner_scope"]) == "collective" {
			return true
		}
	}
	return false
}

// registryCall is the body-carrying variant of registryGetJSON. Panics
// upstream401{} on a 401 — see requireAuth, which recovers it. A caller that
// genuinely needs to see the raw 401 status itself (there are none today)
// would need a variant that skips this.
func (s *server) registryCall(ctx context.Context, sess *session, method, urlPath string, body []byte) ([]byte, int, error) {
	resp, status, err := s.registry.Call(ctx, method, urlPath, body, registryIdentity(sess))
	if status == http.StatusUnauthorized {
		panic(upstream401{})
	}
	return resp, status, err
}

// registryGetArray GETs a bare-array list endpoint (ADR-0139) and returns the
// rows and response header. Replaces registryGetJSON + listFromMap for endpoints
// migrated off the wrapped body shape.
func (s *server) registryGetArray(ctx context.Context, sess *session, urlPath string) ([]map[string]any, http.Header, error) {
	resp, err := s.registry.CallResp(ctx, http.MethodGet, urlPath, nil, registryIdentity(sess))
	if err != nil {
		return nil, nil, err
	}
	if resp.Status == http.StatusUnauthorized {
		panic(upstream401{})
	}
	if resp.Status != http.StatusOK {
		return nil, nil, &svcclient.StatusError{Status: resp.Status, Body: string(resp.Body)}
	}
	var rows []map[string]any
	if err := json.Unmarshal(resp.Body, &rows); err != nil {
		return nil, nil, err
	}
	return rows, resp.Header, nil
}

// registryListAll follows rel=next Link headers to exhaustion, returning every
// row across all pages. Use for internal lookups that need the full set (pickers,
// context resolvers, @-mention resolution) — never silently truncate at page 1.
func (s *server) registryListAll(ctx context.Context, sess *session, urlPath string) ([]map[string]any, error) {
	rows, _, err := s.registryListAllWithTotal(ctx, sess, urlPath)
	return rows, err
}

// registryListAllWithTotal is registryListAll plus the collection's
// X-Total-Count (ADR-0139 §8), read from the first page — the page-independent
// total for "N of M" displays. total is -1 when the endpoint emits no count.
func (s *server) registryListAllWithTotal(ctx context.Context, sess *session, urlPath string) ([]map[string]any, int, error) {
	var all []map[string]any
	total := -1
	next := urlPath
	for first := true; next != ""; first = false {
		rows, hdr, err := s.registryGetArray(ctx, sess, next)
		if err != nil {
			return nil, total, err
		}
		if first {
			total = svcclient.TotalCount(hdr)
		}
		all = append(all, rows...)
		next = svcclient.NextLink(hdr)
	}
	return all, total, nil
}

// listFromMap extracts a []map[string]any from under key, falling back to
// svcclient.BareListKey for an ADR-0139 bare-array response — so this works
// uniformly whether the endpoint still uses the pre-ADR-0139 keyed envelope
// or has migrated to the bare-array standard.
func listFromMap(m map[string]any, key string) []map[string]any {
	out := []map[string]any{}
	a, ok := m[key].([]any)
	if !ok {
		a, ok = m[svcclient.BareListKey].([]any)
	}
	if !ok {
		return out
	}
	for _, row := range a {
		if rr, ok := row.(map[string]any); ok {
			out = append(out, rr)
		}
	}
	return out
}
