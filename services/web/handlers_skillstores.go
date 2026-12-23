// Packaging stores on the skill editor (ADR-0085). The owner curates which of their
// stores package with the skill; the bound stores' items ship in every YNH bundle that
// carries the skill, flat under skills/<name>/references/. Mirrors the agent grounding
// panel (handlers_agentgrounding.go): an HTMX fragment listing what's bound + a name-
// picker to bind one more, with bind/unbind re-rendering.
//
// Routes (mounted under both /workspaces/{slug}/... and the /workspace/... alias):
//
//	GET  /workspaces/{slug}/skills/{id}/stores          the fragment
//	POST /workspaces/{slug}/skills/{id}/stores/bind      bind a store (by id, picked by NAME)
//	POST /workspaces/{slug}/skills/{id}/stores/unbind    remove a binding (by id)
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

// GET .../stores — the packaging stores fragment.
func (s *server) handleSkillStoresFragment(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	s.renderFragment(w, "fragment_skill_stores", s.skillStoresData(r.Context(), sess, r.PathValue("slug"), r.PathValue("id")))
}

// POST .../stores/bind — bind a store to the skill (grain=store, kind=skill).
func (s *server) handleSkillStoresBind(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	storeID := strings.TrimSpace(r.FormValue("store_id"))
	data := s.skillStoresData(r.Context(), sess, slug, skillID)
	if storeID == "" {
		data["Error"] = "Pick a store to package with this skill."
		s.renderFragment(w, "fragment_skill_stores", data)
		return
	}
	body, _ := json.Marshal(map[string]string{
		"grain": "store", "context_kind": "skill", "context_id": skillID,
	})
	respBody, status, err := s.registryCall(r.Context(), sess, http.MethodPost,
		"/v1/stores/"+url.PathEscape(storeID)+"/bindings", body)
	if err != nil || status >= 400 {
		// Re-read so the fresh data carries the error (skillStoresData rebuilds it).
		data = s.skillStoresData(r.Context(), sess, slug, skillID)
		data["Error"] = registryError(respBody, status, err, "could not package this skill")
		s.renderFragment(w, "fragment_skill_stores", data)
		return
	}
	s.renderFragment(w, "fragment_skill_stores", s.skillStoresData(r.Context(), sess, slug, skillID))
}

// POST .../stores/unbind — remove a packaging binding.
func (s *server) handleSkillStoresUnbind(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	bindingID := strings.TrimSpace(r.FormValue("binding_id"))
	if bindingID != "" {
		_, _, _ = s.registryCall(r.Context(), sess, http.MethodDelete,
			"/v1/bindings/"+url.PathEscape(bindingID), nil)
	}
	s.renderFragment(w, "fragment_skill_stores", s.skillStoresData(r.Context(), sess, slug, skillID))
}

// skillStoresData builds the fragment view: the stores already packaging the skill (each
// with its unbind binding id), plus the owner's bindable stores as NAME options (excluding
// ones already bound). github-repo stores ARE bindable here — at export time the github
// adapter lists/fetches the repo's files into references/ just like the byte-bearing
// backends do.
func (s *server) skillStoresData(ctx context.Context, sess *session, slug, skillID string) map[string]any {
	data := map[string]any{"Slug": slug, "SkillID": skillID, "Me": sess}

	bound := []map[string]any{}
	boundIDs := map[string]bool{}
	if resp, err := s.registryGetJSON(ctx, sess, "/v1/skills/"+url.PathEscape(skillID)+"/stores"); err == nil {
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
