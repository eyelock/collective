// Associate network — a Partner's durable, person-level relationships (ADR-0077).
// An edge is a network_membership row at tier='associate'; the introducing
// Partner is the workspace owner, so attribution + messaging attach to them.
// Edges are created by bring-on-board (invitations.go), not added here; this
// file lists, annotates, and removes them. Removal cascade-revokes everything
// the introducer granted (project shares + project memberships).
package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/httpx"
)

// GET /v1/workspaces/{slug}/network?collective_id=<slug>&caller=<uuid>
// Paginated (#600, ADR-0139) for consistency with #598/#599, even though an
// Associate roster is small and hand-curated in practice (live data tops out
// at a couple per introducer).
func (s *server) handleListNetwork(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	wsID := s.resolveWorkspaceOrNotFound(w, r, cid, r.PathValue("slug"))
	if wsID == "" {
		return
	}
	if !s.requirePermission(w, r, cid, caller, "network:manage", "workspace", wsID) {
		return
	}
	introducer, err := s.network.WorkspaceOwner(r.Context(), wsID)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("owner lookup failed"))
		return
	}
	limit, offset := httpx.ParseLimitOffset(r)
	out, err := s.network.ListNetwork(r.Context(), introducer, limit+1, offset)
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("query failed"))
		return
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
		next := r.URL.Query()
		next.Set("limit", strconv.Itoa(limit))
		next.Set("offset", strconv.Itoa(offset+limit))
		httpx.SetNextLink(w, r.URL.Path, next)
	}
	if total, cerr := s.network.CountNetwork(r.Context(), introducer); cerr != nil {
		s.logger.Error("count network failed", "err", cerr, "collective", cid, "introducer", introducer)
	} else {
		httpx.SetTotalCount(w, total)
	}
	respondJSON(w, http.StatusOK, out)
}

// GET /v1/me/introducer — the Associate's "who brought me on board" (ADR-0077
// §5). Read-only, self-scoped: the caller reads their OWN inbound edge, so no
// extra permission beyond an authenticated caller. 404 when the caller has no
// active inbound edge (a full Partner, or a removed associate).
func (s *server) handleMyIntroducer(w http.ResponseWriter, r *http.Request) {
	if s.requireCollective(w, r) == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	v, err := s.network.IntroducerOf(r.Context(), caller)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, errBody("no introducer"))
		return
	}
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("query failed"))
		return
	}
	respondJSON(w, http.StatusOK, v)
}

type annotateRequest struct {
	Annotation string `json:"annotation"`
}

// PATCH /v1/network/{edge_id}?collective_id=<slug>&caller=<uuid>
func (s *server) handleAnnotateEdge(w http.ResponseWriter, r *http.Request) {
	_, _, edge, ok := s.requireEdgeManage(w, r)
	if !ok {
		return
	}
	var req annotateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, errBody("invalid JSON"))
		return
	}
	note, err := cleanAnnotation(req.Annotation)
	if err != nil {
		respondJSON(w, http.StatusBadRequest, errBody(err.Error()))
		return
	}
	if _, err := s.network.AnnotateEdge(r.Context(), edge.ID, note); err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("annotate failed"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// DELETE /v1/network/{edge_id}?collective_id=<slug>&caller=<uuid>
// Removes the durable Associate relationship: drops the edge and cascade-revokes
// the introducer's live project shares + project memberships for this person, in
// one audited transaction (ADR-0077). The partners row stays for history.
func (s *server) handleRemoveFromNetwork(w http.ResponseWriter, r *http.Request) {
	cid, caller, edge, ok := s.requireEdgeManage(w, r)
	if !ok {
		return
	}
	revoked, err := s.network.RemoveAssociate(r.Context(), cid, edge.ID, caller)
	if err != nil {
		s.logger.Error("remove associate failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, errBody("remove failed"))
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"status": "ok", "revoked_shares": revoked})
}

// requireEdgeManage runs the full pipeline for an edge-addressed mutation:
// resolve collective + caller, load the edge (scoped by collective → tenant
// isolation), and require network:manage on the edge's workspace. Returns the
// edge + ok=true when the caller may proceed.
func (s *server) requireEdgeManage(w http.ResponseWriter, r *http.Request) (cid, caller string, edge networkEdge, ok bool) {
	cid = s.requireCollective(w, r)
	if cid == "" {
		return "", "", networkEdge{}, false
	}
	caller = s.requireCaller(w, r)
	if caller == "" {
		return "", "", networkEdge{}, false
	}
	edge, err := s.network.EdgeByID(r.Context(), cid, r.PathValue("edge_id"))
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, errBody("network membership not found"))
		return "", "", networkEdge{}, false
	}
	if err != nil {
		respondJSON(w, http.StatusInternalServerError, errBody("lookup failed"))
		return "", "", networkEdge{}, false
	}
	if !s.requirePermission(w, r, cid, caller, "network:manage", "workspace", edge.WorkspaceID) {
		return "", "", networkEdge{}, false
	}
	return cid, caller, edge, true
}

// errBody is the registry's standard error envelope.
func errBody(reason string) map[string]string {
	return map[string]string{"status": "error", "reason": reason}
}
