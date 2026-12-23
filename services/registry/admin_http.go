// Collective admin console data API (Phase 3 #10, ADR-0042/0045).
//
//	GET /v1/admin/members  — every Partner + their collective-scoped roles
//	GET /v1/admin/channels — every notification channel + delivery-health rollup
//	GET /v1/admin/audit    — the collective-wide ACL audit trail (acl_changes)
//
// All gated by collective:admin at collective scope (ADR-0088) — the admin
// surface's own permission, replacing the ADR-0042-era billing:read overload
// ("can read billing" == "is a collective admin"). RBAC is enforced here, in
// the registry, never read from role tables by the web layer (ADR-0037).
//
// collective_id is resolved from the forwarded JWT, never the URL (ADR-0021).
package main

import (
	"net/http"
	"strconv"

	"github.com/eyelock/collective/libs/httpx"
)

// auditLimit caps the collective-wide ACL audit feed — recent activity only,
// not an archive (the per-agent ACL history page is the deep view).
const auditLimit = 100

// adminGate resolves the collective + caller and enforces collective:admin
// (ADR-0088). Returns the collective id, or "" when it has already written
// the 4xx response (callers must return on "").
func (s *server) adminGate(w http.ResponseWriter, r *http.Request) string {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return ""
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return ""
	}
	if !s.requirePermission(w, r, cid, caller, "collective:admin", ScopeCollective, cid) {
		return ""
	}
	return cid
}

// GET /v1/admin/members
func (s *server) handleListMembers(w http.ResponseWriter, r *http.Request) {
	cid := s.adminGate(w, r)
	if cid == "" {
		return
	}
	limit, offset := httpx.ParseLimitOffset(r)
	members, err := s.acl.ListCollectiveMembers(r.Context(), cid, limit+1, offset)
	if err != nil {
		s.logger.Error("list collective members failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	hasMore := len(members) > limit
	if hasMore {
		members = members[:limit]
		next := r.URL.Query()
		next.Set("limit", strconv.Itoa(limit))
		next.Set("offset", strconv.Itoa(offset+limit))
		httpx.SetNextLink(w, r.URL.Path, next)
	}

	// X-Total-Count (ADR-0139 §8): the full member count, page-independent, so
	// the admin console can show "N of M". Opt-in metadata — a count failure is
	// non-fatal, the list still returns without the size hint.
	if total, cerr := s.acl.CountCollectiveMembers(r.Context(), cid); cerr != nil {
		s.logger.Error("count collective members failed", "err", cerr)
	} else {
		httpx.SetTotalCount(w, total)
	}

	respondJSON(w, http.StatusOK, members)
}

// GET /v1/admin/channels
func (s *server) handleListAdminChannels(w http.ResponseWriter, r *http.Request) {
	cid := s.adminGate(w, r)
	if cid == "" {
		return
	}
	routes, err := s.channels.ListCollectiveRoutes(r.Context(), cid)
	if err != nil {
		s.logger.Error("list collective routes failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"routes": routes})
}

// GET /v1/admin/audit
func (s *server) handleListAdminAudit(w http.ResponseWriter, r *http.Request) {
	cid := s.adminGate(w, r)
	if cid == "" {
		return
	}
	changes, err := s.acl.ListCollectiveACLChanges(r.Context(), cid, auditLimit)
	if err != nil {
		s.logger.Error("list collective acl changes failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"changes": changes})
}
