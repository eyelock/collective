// Shared helpers for registry handlers.
//
// Every authenticated route follows the same pattern:
//  1. Resolve collective_id from ?collective_id=<slug>  (requireCollective)
//  2. Resolve caller from ?caller=<uuid>                 (requireCaller)
//  3. Check permission via Wave 0 HasPermission         (requirePermission)
//
// Each helper writes the appropriate 4xx response and returns "" on failure
// so the caller can early-return.
package main

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// requireCaller returns the verified partner_id stamped into context by the
// auth middleware from the forwarded JWT (ADR-0031). Writes 401 + returns ""
// if absent (should not happen behind the middleware) or malformed.
func (s *server) requireCaller(w http.ResponseWriter, r *http.Request) string {
	caller := callerFromContext(r.Context())
	if caller == "" {
		respondJSON(w, http.StatusUnauthorized, map[string]string{
			"status": "denied", "reason": "caller not resolved from token",
		})
		return ""
	}
	if _, err := uuid.Parse(caller); err != nil {
		respondJSON(w, http.StatusUnauthorized, map[string]string{
			"status": "denied", "reason": "token caller is not a UUID",
		})
		return ""
	}
	return caller
}

// requirePermission combines HasPermission + 403 response on denial.
// Returns true if allowed; writes 403 and returns false otherwise.
func (s *server) requirePermission(
	w http.ResponseWriter, r *http.Request,
	collectiveID, callerID, permission, scopeType, scopeID string,
) bool {
	allowed, err := s.rbac.HasPermission(r.Context(), collectiveID, callerID, permission, scopeType, scopeID)
	if err != nil {
		s.logger.Error("permission check failed", "err", err, "permission", permission)
		respondJSON(w, http.StatusInternalServerError, map[string]string{
			"status": "error", "reason": "permission check failed",
		})
		return false
	}
	if !allowed {
		respondJSON(w, http.StatusForbidden, map[string]string{
			"status": "denied",
			"reason": "missing permission: " + permission,
		})
		return false
	}
	return true
}

// resolveWorkspace returns the workspace id for (collective, slug), or
// writes 404 and returns "" on miss.
func (s *server) resolveWorkspace(ctx context.Context, collectiveID, slug string) (string, error) {
	return s.workspaces.ResolveWorkspace(ctx, collectiveID, slug)
}

// resolveWorkspaceOrNotFound is the HTTP-wrapped variant — writes 404 on
// miss, 500 on other error, and returns "" in both cases.
func (s *server) resolveWorkspaceOrNotFound(w http.ResponseWriter, r *http.Request, collectiveID, slug string) string {
	id, err := s.resolveWorkspace(r.Context(), collectiveID, slug)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusNotFound, map[string]string{
			"status": "error", "reason": "workspace not found",
		})
		return ""
	}
	if err != nil {
		s.logger.Error("resolve workspace failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{
			"status": "error", "reason": "lookup failed",
		})
		return ""
	}
	return id
}

// resolvePartnerByUsername returns the partner id for (collective, username).
// Used by member-grant and transfer endpoints that take a username in the
// body and need a UUID to write into role_assignments.
func (s *server) resolvePartnerByUsername(ctx context.Context, collectiveID, username string) (string, error) {
	return s.workspaces.ResolvePartnerByUsername(ctx, collectiveID, username)
}

// resolvePartnerRef resolves a /v1/partners/{username} path key to a partner
// id. A raw partner UUID is accepted as-is (the web admin console holds ids,
// not usernames); anything else resolves as a username within the collective.
// A UUID-shaped username would lose to this ordering — usernames are
// human-chosen slugs, so that case is pathological, not practical.
func (s *server) resolvePartnerRef(ctx context.Context, collectiveID, ref string) (string, error) {
	if _, err := uuid.Parse(ref); err == nil {
		return ref, nil
	}
	return s.resolvePartnerByUsername(ctx, collectiveID, ref)
}
