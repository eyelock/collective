// Agent publications — Wave 2 C5.
//
// Marketplace surface for downloadable plugins (YNH export).
//
// Three discovery endpoints (unauthenticated — published agents are by
// definition discoverable):
//
//	GET  /v1/marketplace.json                          — collective-wide listing
//	GET  /v1/partners/{username}/marketplace.json      — per-Partner subset
//	GET  /v1/agents/{id}/bundle                        — published plugin.json
//
// Two control endpoints (owner-gated):
//
//	POST /v1/agents/{id}/publish                       — add to marketplace
//	POST /v1/agents/{id}/unpublish                     — remove from marketplace
//
// Bundles are materialised on demand from the live agent + its current
// ACLs. We don't store bundle bytes. The ACL contract in the bundle is a
// snapshot at fetch time; live access is always gated by the source
// collective's agent_acls regardless of what an installed bundle claims.
package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
)

// POST /v1/agents/{id}/publish?collective_id=<slug>&caller=<uuid>
// Requires agent:publish on the agent's workspace (or equivalent — for now
// we'll piggy-back on agent:create).
func (s *server) handlePublishAgent(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	agentID := r.PathValue("id")

	// Load the agent to confirm ownership + permission (reuses aclStore.AgentMeta).
	ownerPartner, workspaceID, err := s.acl.AgentMeta(r.Context(), cid, agentID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return
	}
	if !s.requirePermission(w, r, cid, caller, "agent:create", "workspace", workspaceID) {
		return
	}

	// Upsert: re-publishing an agent refreshes published_at, no duplicate row.
	if err := s.publications.Publish(r.Context(), cid, agentID, ownerPartner); err != nil {
		s.logger.Error("publish failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "publish failed"})
		return
	}
	slug, _ := s.publications.LoadCollectiveSlug(r.Context(), cid)
	respondJSON(w, http.StatusOK, map[string]any{
		"status":     "ok",
		"agent_id":   agentID,
		"bundle_url": bundleURL(collectivePublicBase(s.publicBaseURL, slug), agentID),
	})
}

// POST /v1/agents/{id}/unpublish?collective_id=<slug>&caller=<uuid>
func (s *server) handleUnpublishAgent(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	agentID := r.PathValue("id")

	_, workspaceID, err := s.acl.AgentMeta(r.Context(), cid, agentID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not found"})
		return
	}
	if !s.requirePermission(w, r, cid, caller, "agent:create", "workspace", workspaceID) {
		return
	}

	removed, err := s.publications.Unpublish(r.Context(), cid, agentID)
	if err != nil {
		s.logger.Error("unpublish failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "unpublish failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "removed": removed})
}

// GET /v1/marketplace.json?collective_id=<slug>
// Unauthenticated. Returns the YNH-compatible marketplace listing.
func (s *server) handleMarketplaceJSON(w http.ResponseWriter, r *http.Request) {
	cid := s.collectiveForPublicRead(w, r)
	if cid == "" {
		return
	}
	slug, _ := s.publications.LoadCollectiveSlug(r.Context(), cid)
	entries, err := s.loadMarketplaceEntries(r, cid, "", slug)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"name":        slug,
		"description": "Collective " + slug + " — published agents marketplace",
		"owner":       map[string]string{"name": slug, "url": collectivePublicBase(s.publicBaseURL, slug)},
		"plugins":     entries,
	})
}

// GET /v1/partners/{username}/marketplace.json?collective_id=<slug>
// Unauthenticated. Filtered to one Partner's published agents.
func (s *server) handlePartnerMarketplaceJSON(w http.ResponseWriter, r *http.Request) {
	cid := s.collectiveForPublicRead(w, r)
	if cid == "" {
		return
	}
	username := r.PathValue("username")
	slug, _ := s.publications.LoadCollectiveSlug(r.Context(), cid)
	entries, err := s.loadMarketplaceEntries(r, cid, username, slug)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"name":        username,
		"description": "Agents published by " + username,
		"owner":       map[string]string{"name": username, "url": collectivePublicBase(s.publicBaseURL, slug) + "/v1/partners/" + username},
		"plugins":     entries,
	})
}

// GET /v1/agents/{id}/bundle?collective_id=<slug>
// Unauthenticated. Returns the YNH plugin.json shape for the published
// agent. 404 if the agent isn't published (or doesn't exist).
func (s *server) handleAgentBundle(w http.ResponseWriter, r *http.Request) {
	cid := s.collectiveForPublicRead(w, r)
	if cid == "" {
		return
	}
	agentID := r.PathValue("id")

	b, err := s.publications.LoadBundle(r.Context(), cid, agentID)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "agent not published"})
		return
	}

	// Snapshot the current ACL contract (reuses aclStore.ListACLs; aclRow's
	// json tags serialise to the {subject,level} shape the bundle expects).
	acls, err := s.acl.ListACLs(r.Context(), cid, agentID)
	if err != nil {
		s.logger.Error("bundle acl load failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "acl query failed"})
		return
	}
	slug, _ := s.publications.LoadCollectiveSlug(r.Context(), cid)
	bundle := buildBundle(b, acls, agentID, collectivePublicBase(s.publicBaseURL, slug))
	body, _ := json.Marshal(bundle) // map[string]any with only primitive values; cannot fail
	if s.signingKey != nil {
		sig := ed25519.Sign(s.signingKey, body)
		w.Header().Set("X-Collective-Signature", base64.StdEncoding.EncodeToString(sig))
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// loadMarketplaceEntries returns the per-collective listing, optionally
// filtered by partner username.
func (s *server) loadMarketplaceEntries(r *http.Request, cid, username, slug string) ([]map[string]any, error) {
	rows, err := s.publications.MarketplaceRows(r.Context(), cid, username)
	if err != nil {
		s.logger.Error("marketplace query failed", "err", err)
		return nil, err
	}
	return buildMarketplaceEntries(rows, collectivePublicBase(s.publicBaseURL, slug)), nil
}
