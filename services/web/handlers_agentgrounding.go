// Grounding stores on the agent detail page (ADR-0082). The owner curates which of
// their stores ground the agent; the bound stores' items travel in the agent's YNH
// bundle. The section follows the Skills/Bundle fragment idiom: an HTMX fragment that
// lists what's bound + a name-picker to bind one more, with bind/unbind re-rendering.
//
// Routes (mounted under both /workspaces/{slug}/... and the /workspace/... alias):
//
//	GET  /workspaces/{slug}/agents/{id}/grounding          the fragment
//	POST /workspaces/{slug}/agents/{id}/grounding/bind      bind a store (by id, picked by NAME)
//	POST /workspaces/{slug}/agents/{id}/grounding/unbind    remove a binding (by id)
//
// No UUIDs are typed: stores are picked from a name dropdown; the binding id rides a
// hidden field on the unbind button.
package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// GET .../grounding — the Grounding stores fragment.
func (s *server) handleAgentGroundingFragment(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	s.renderFragment(w, "fragment_agent_grounding", s.agentGroundingData(r.Context(), sess, r.PathValue("slug"), r.PathValue("id")))
}

// POST .../grounding/bind — bind a store to the agent (grain=store, kind=agent).
func (s *server) handleAgentGroundingBind(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	agentID := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	storeID := strings.TrimSpace(r.FormValue("store_id"))
	data := s.agentGroundingData(r.Context(), sess, slug, agentID)
	if storeID == "" {
		data["Error"] = "Pick a store to ground this agent."
		s.renderFragment(w, "fragment_agent_grounding", data)
		return
	}
	body, _ := json.Marshal(map[string]string{
		"grain": "store", "context_kind": "agent", "context_id": agentID,
	})
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/stores/"+url.PathEscape(storeID)+"/bindings", body)
	if err != nil || status >= 400 {
		// Re-read so the fresh data carries the error (agentGroundingData rebuilds it).
		data = s.agentGroundingData(r.Context(), sess, slug, agentID)
		data["Error"] = registryError(respBody, status, err, "could not ground this agent")
		s.renderFragment(w, "fragment_agent_grounding", data)
		return
	}
	s.renderFragment(w, "fragment_agent_grounding", s.agentGroundingData(r.Context(), sess, slug, agentID))
}

// POST .../grounding/unbind — remove a grounding binding.
func (s *server) handleAgentGroundingUnbind(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	agentID := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	bindingID := strings.TrimSpace(r.FormValue("binding_id"))
	if bindingID != "" {
		_, _, _ = s.registryCall(r.Context(), sess, http.MethodDelete,
			"/v1/bindings/"+url.PathEscape(bindingID), nil)
	}
	s.renderFragment(w, "fragment_agent_grounding", s.agentGroundingData(r.Context(), sess, slug, agentID))
}

// agentGroundingData builds the fragment view: the stores already bound to the agent at
// runtime (each with its unbind binding id), plus the owner's bindable stores as NAME
// options (excluding ones already bound). This is the runtime grain (ADR-0085) — material
// available to the agent live at runtime, not in the bundle download — so every backend is
// bindable (no byte-bearing constraint, which only mattered for the old bundle placement).
func (s *server) agentGroundingData(ctx context.Context, sess *session, slug, agentID string) map[string]any {
	data := map[string]any{"Slug": slug, "AgentID": agentID, "Me": sess}

	bound := []map[string]any{}
	boundIDs := map[string]bool{}
	if resp, err := s.registryGetJSON(ctx, sess, "/v1/agents/"+url.PathEscape(agentID)+"/stores"); err == nil {
		for _, st := range listFromMap(resp, "stores") {
			bound = append(bound, st)
			boundIDs[str(st["store_id"])] = true
		}
	}
	data["Bound"] = bound

	var options []NameOption
	if resp, err := s.registryGetJSON(ctx, sess, "/v1/workspaces/"+url.PathEscape(slug)+"/stores"); err == nil {
		for _, st := range listFromMap(resp, "stores") {
			id := str(st["store_id"])
			if id == "" || boundIDs[id] {
				continue
			}
			options = append(options, NameOption{Label: str(st["name"]), Value: id})
		}
	}
	sortOptions(options)
	data["StoreOptions"] = options
	return data
}
