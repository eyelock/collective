// Notification routing endpoints (ADR-0030, ADR-0122). The `channels` table's
// two jobs are split into two resources:
//
//	delivery routes (outbound — "reach me there", via a carrier integration):
//	  POST   /v1/partners/{username}/delivery-routes   add a route
//	  GET    /v1/partners/{username}/delivery-routes   list the partner's routes
//	  GET    /v1/partners/{username}/carriers?adapter= list carrier choices (by name)
//	  PATCH  /v1/delivery-routes/{id}                  toggle enabled
//	  DELETE /v1/delivery-routes/{id}                  remove a route
//	  POST   /v1/delivery-routes/{id}/test            send a test notification
//
//	identity links (inbound — "this handle is mine", counted once proven):
//	  POST   /v1/partners/{username}/identity-links    add a link, not yet proven
//	  GET    /v1/partners/{username}/identity-links    list the partner's links
//	  DELETE /v1/identity-links/{id}                   remove a link
//
// Auth posture: callers manage only their own routes/identities. Co-admins get
// no back door — contact preferences are the partner's own. The one exception: a
// collective admin releases a handle a deactivated member still holds
// (held_handles.go).
package main

import (
	"encoding/json"
	"net/http"
	"strings"
)

// requireOwnPartner resolves {username} and confirms it is the caller. Writes
// the 404/403 response and returns ok=false on failure.
func (s *server) requireOwnPartner(w http.ResponseWriter, r *http.Request, cid, caller string) (string, bool) {
	username := r.PathValue("username")
	ownerID, err := s.resolvePartnerByUsername(r.Context(), cid, username)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "partner not found"})
		return "", false
	}
	if ownerID != caller {
		respondJSON(w, http.StatusForbidden, map[string]string{"status": "error", "reason": "you can only manage your own routing"})
		return "", false
	}
	return ownerID, true
}

// ---- delivery routes -------------------------------------------------------

func (s *server) handleCreateRoute(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	if _, ok := s.requireOwnPartner(w, r, cid, caller); !ok {
		return
	}

	var req struct {
		Adapter   string `json:"adapter"`
		CarrierID string `json:"carrier_id"`
		Address   string `json:"address"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	req.Adapter = strings.TrimSpace(req.Adapter)
	req.CarrierID = strings.TrimSpace(req.CarrierID)
	req.Address = strings.TrimSpace(req.Address)
	if req.Adapter == "" || req.CarrierID == "" || req.Address == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "adapter, carrier_id and address are required"})
		return
	}
	// Carrier must be a valid choice for this partner on this adapter (own or
	// collective-offered, ADR-0122). Reach-validation itself is send-time.
	ok, err := s.channels.CarrierValid(r.Context(), cid, caller, req.Adapter, req.CarrierID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "carrier check failed"})
		return
	}
	if !ok {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "carrier is not an available integration for this adapter"})
		return
	}
	id, err := s.channels.CreateRoute(r.Context(), cid, caller, req.Adapter, req.CarrierID, req.Address)
	if err != nil {
		s.logger.Error("route insert failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "insert failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok", "route_id": id})
}

func (s *server) handleListRoutes(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	if _, ok := s.requireOwnPartner(w, r, cid, caller); !ok {
		return
	}
	out, err := s.channels.ListRoutes(r.Context(), cid, caller)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"routes": out})
}

func (s *server) handleListCarriers(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	if _, ok := s.requireOwnPartner(w, r, cid, caller); !ok {
		return
	}
	adapter := strings.TrimSpace(r.URL.Query().Get("adapter"))
	if adapter == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "adapter query param required"})
		return
	}
	out, err := s.channels.ListCarriers(r.Context(), cid, caller, adapter)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"carriers": out})
}

func (s *server) handlePatchRoute(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	if req.Enabled == nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "enabled field required"})
		return
	}
	affected, err := s.channels.SetRouteEnabled(r.Context(), r.PathValue("id"), cid, caller, *req.Enabled)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}
	if affected == 0 {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "route not found or not yours"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *server) handleDeleteRoute(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	affected, err := s.channels.DeleteRoute(r.Context(), r.PathValue("id"), cid, caller)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "delete failed"})
		return
	}
	if affected == 0 {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "route not found or not yours"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *server) handleTestRoute(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	id := r.PathValue("id")
	adapter, _, enabled, hasCarrier, err := s.channels.LoadOwnedRoute(r.Context(), id, cid, caller)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "route not found or not yours"})
		return
	}
	if !enabled {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "route is disabled"})
		return
	}
	if !hasCarrier {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "route has no carrier — pick an integration first"})
		return
	}
	notifID, err := s.channels.InsertTestNotification(r.Context(), cid, caller, id)
	if err != nil {
		s.logger.Error("test notification insert failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "notification insert failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "notification_id": notifID, "adapter": adapter})
}

// ---- identity links --------------------------------------------------------

func (s *server) handleCreateIdentity(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	if _, ok := s.requireOwnPartner(w, r, cid, caller); !ok {
		return
	}
	var req struct {
		Adapter       string `json:"adapter"`
		Address       string `json:"address"`
		IntegrationID string `json:"integration_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	req.Adapter = strings.TrimSpace(req.Adapter)
	req.Address = strings.TrimSpace(req.Address)
	req.IntegrationID = strings.TrimSpace(req.IntegrationID)
	if req.Adapter == "" || req.Address == "" {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "adapter and address are required"})
		return
	}
	// A Slack, GitHub or JIRA handle means something only inside one integration,
	// so the link names it and it must be one this member may use: the same gate
	// the delivery carrier uses. An email address names none, so one sent with it
	// is dropped.
	switch req.Adapter {
	case "email":
		req.IntegrationID = ""
	case "slack", "github", "jira":
		if req.IntegrationID == "" {
			respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "name the " + req.Adapter + " integration this handle is in"})
			return
		}
		if ok, err := s.channels.CarrierValid(r.Context(), cid, caller, req.Adapter, req.IntegrationID); err != nil {
			respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "integration check failed"})
			return
		} else if !ok {
			respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "unknown integration for this adapter"})
			return
		}
	default:
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "adapter must be slack, github, jira or email"})
		return
	}
	id, err := s.channels.CreateIdentity(r.Context(), cid, caller, req.Adapter, req.Address, req.IntegrationID)
	if err != nil {
		s.logger.Error("identity insert failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "insert failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok", "identity_id": id})
}

func (s *server) handleListIdentities(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	if _, ok := s.requireOwnPartner(w, r, cid, caller); !ok {
		return
	}
	out, err := s.channels.ListIdentities(r.Context(), cid, caller)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"identities": out})
}

func (s *server) handleDeleteIdentity(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	affected, err := s.channels.DeleteIdentity(r.Context(), r.PathValue("id"), cid, caller)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "delete failed"})
		return
	}
	if affected == 0 {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "identity not found or not yours"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
