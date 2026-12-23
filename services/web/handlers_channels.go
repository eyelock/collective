// handlers_channels.go — notification routing UI (ADR-0122). Two surfaces under
// workspace settings:
//
//   - Delivery (outbound): delivery routes = adapter + carrier integration +
//     address. Proxies the registry's /v1/partners/{username}/delivery-routes.
//   - Identity (inbound): identity links = adapter + address. Proxies the
//     registry's /v1/partners/{username}/identity-links.
//
// All routes proxy to the registry; only the calling Partner's own rows are
// visible. No UUIDs reach the user — a carrier is chosen by name (its <option>
// value encodes "adapter:integration_id" so no separate adapter field or
// client-side lookup is needed).
package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

func (s *server) handleAddRoute(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	adapter, carrierID, _ := strings.Cut(strings.TrimSpace(r.FormValue("carrier")), ":")
	body, _ := json.Marshal(map[string]string{
		"adapter":    adapter,
		"carrier_id": carrierID,
		"address":    strings.TrimSpace(r.FormValue("address")),
	})
	_, _, _ = s.registryCall(r.Context(), sess, "POST",
		"/v1/partners/"+url.PathEscape(sess.Username)+"/delivery-routes", body)
	http.Redirect(w, r, "/workspace/settings?tab=delivery", http.StatusSeeOther)
}

func (s *server) handleDeleteRoute(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_, _, _ = s.registryCall(r.Context(), sess, "DELETE",
		"/v1/delivery-routes/"+url.PathEscape(r.PathValue("route_id")), nil)
	http.Redirect(w, r, "/workspace/settings?tab=delivery", http.StatusSeeOther)
}

func (s *server) handleTestRoute(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_, _, _ = s.registryCall(r.Context(), sess, "POST",
		"/v1/delivery-routes/"+url.PathEscape(r.PathValue("route_id"))+"/test", nil)
	http.Redirect(w, r, "/workspace/settings?tab=delivery&flash=Test+notification+queued", http.StatusSeeOther)
}

func (s *server) handleAddIdentity(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	// The "integration" option encodes adapter:integration_id (like a delivery
	// carrier) — the identity is tied to that specific bound integration (ADR-0135).
	adapter, integrationID, _ := strings.Cut(strings.TrimSpace(r.FormValue("integration")), ":")
	body, _ := json.Marshal(map[string]string{
		"adapter":        adapter,
		"integration_id": integrationID,
		"address":        strings.TrimSpace(r.FormValue("address")),
	})
	_, _, _ = s.registryCall(r.Context(), sess, "POST",
		"/v1/partners/"+url.PathEscape(sess.Username)+"/identity-links", body)
	http.Redirect(w, r, "/profile?tab=integration-identities", http.StatusSeeOther)
}

func (s *server) handleDeleteIdentity(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	_, _, _ = s.registryCall(r.Context(), sess, "DELETE",
		"/v1/identity-links/"+url.PathEscape(r.PathValue("identity_id")), nil)
	http.Redirect(w, r, "/profile?tab=integration-identities", http.StatusSeeOther)
}
