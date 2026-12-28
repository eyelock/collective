// handlers_bindings.go — web handlers for binding management (Slice C of the
// binding management plan). All routes proxy to the gateway and redirect back
// to the source page (PRG pattern, no token-losing).
//
// Routes:
//
//	POST   /forums/{id}/bindings              — create forum binding
//	POST   /discussions/{id}/bindings         — create discussion binding
//	DELETE /bindings/discussion/{id}?return=  — delete; returns to ?return URL
//	POST   /tickets/{id}/bindings             — create ticket binding
//	DELETE /bindings/task/{id}?return=        — delete ticket binding
//
// Container browsing for the binding dropdown:
//
//	GET    /integrations/{id}/containers — htmx-friendly JSON proxy
package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// bindingBody builds the gateway binding-create payload from the form. Beyond
// the legacy adapter_type/external_ref/is_primary, it carries the ADR-0070
// partner_integration_id + container_id when the Partner picked one of their
// own registered integrations (the binding picker). They're omitted when empty
// so the gateway falls back to collective-level credentials as before.
func bindingBody(r *http.Request) []byte {
	m := map[string]any{
		"adapter_type": strings.TrimSpace(r.FormValue("adapter_type")),
		"external_ref": strings.TrimSpace(r.FormValue("external_ref")),
		"is_primary":   r.FormValue("is_primary") == "on" || r.FormValue("is_primary") == "true",
	}
	if pid := strings.TrimSpace(r.FormValue("partner_integration_id")); pid != "" {
		m["partner_integration_id"] = pid
	}
	if cid := strings.TrimSpace(r.FormValue("container_id")); cid != "" {
		m["container_id"] = cid
		// Keep external_ref populated for dispatch back-compat when the Partner
		// picked a container but didn't separately type an external_ref.
		if m["external_ref"] == "" {
			m["external_ref"] = cid
		}
	}
	b, _ := json.Marshal(m)
	return b
}

func (s *server) handleCreateForumBinding(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	forumID := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	_, status, _ := s.gatewayCall(r.Context(), sess, "POST",
		"/v1/forums/"+url.PathEscape(forumID)+"/bindings", bindingBody(r))
	dest := "/forums/" + forumID
	if status == http.StatusConflict {
		// The form lives on the Spines tab, so return there.
		dest = s.messageURL(w, r, dest+"#integrations", "err", bindingTakenMessage)
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
}

func (s *server) handleCreateDiscussionBinding(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	discussionID := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	_, _, _ = s.gatewayCall(r.Context(), sess, "POST",
		"/v1/discussions/"+url.PathEscape(discussionID)+"/bindings", bindingBody(r))
	http.Redirect(w, r, "/discussions/"+discussionID, http.StatusSeeOther)
}

func (s *server) handleDeleteDiscussionBinding(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	bindingID := r.PathValue("id")
	returnTo := localPathOr(r.FormValue("return"), "/forums")
	_, _, _ = s.gatewayCall(r.Context(), sess, "DELETE",
		"/v1/bindings/discussion/"+url.PathEscape(bindingID), nil)
	http.Redirect(w, r, returnTo, http.StatusSeeOther)
}

func (s *server) handleCreateTaskBinding(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	ticketID := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	_, status, _ := s.gatewayCall(r.Context(), sess, "POST",
		"/v1/tickets/"+url.PathEscape(ticketID)+"/bindings", bindingBody(r))
	// Tasks render through the collab lens — the old /tickets/{id} page is gone.
	dest := "/collab/task/" + ticketID
	if status == http.StatusConflict {
		dest = s.messageURL(w, r, dest, "err", bindingTakenMessage)
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
}

func (s *server) handleDeleteTaskBinding(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	bindingID := r.PathValue("id")
	returnTo := localPathOr(r.FormValue("return"), "/tickets")
	_, _, _ = s.gatewayCall(r.Context(), sess, "DELETE",
		"/v1/bindings/ticket/"+url.PathEscape(bindingID), nil)
	http.Redirect(w, r, returnTo, http.StatusSeeOther)
}

// integrationsForSpine returns the caller's own credentials that have the
// given spine enabled (ADR-0180) — a forum binding picks from Discuss-enabled
// credentials, a ticket binding from Tasks-enabled ones. Unlike the retired
// adapter-type-list filter this replaces, a credential whose KIND could
// theoretically back the spine but doesn't have it actually enabled (e.g. a
// GitHub token enabled only for Store) never appears here — the same strict
// rule the Credentials tab's capability chips and the Store tab's pickers
// already enforce. Rows carry owner_scope: the gateway already omits
// collective rows from non-admins (ADR-0091), so visibility is decided per
// row at the source. Best-effort: empty slice on any failure.
func (s *server) integrationsForSpine(ctx context.Context, sess *session, spine string) []map[string]any {
	resp, err := s.gatewayGetJSON(ctx, sess, "/v1/integrations")
	if err != nil {
		return nil
	}
	var out []map[string]any
	for _, pi := range listFromMap(resp, "integrations") {
		if rowHasSpine(pi, spine) {
			out = append(out, pi)
		}
	}
	return out
}

// handleListIntegrationContainers proxies the gateway's per-instance container
// list — the channels/repos behind ONE integration instance of either scope
// (the gateway guards per row: own rows + collective rows). Drives the binding
// picker once an integration is chosen.
//
// GET /integrations/{id}/containers
func (s *server) handleListIntegrationContainers(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	id := r.PathValue("id")

	gwPath := "/v1/integrations/" + url.PathEscape(id) + "/containers"
	if q := r.URL.RawQuery; q != "" {
		gwPath += "?" + q
	}

	body, status, err := s.gatewayCall(r.Context(), sess, "GET", gwPath, nil)
	if err != nil {
		http.Error(w, "gateway unreachable", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
