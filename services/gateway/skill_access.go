// The one permission check every /v1/skills/{id}/... route shares, and
// draft-from-transcript when it adds to an existing skill.
package main

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// skillAccess is what a route does with a skill, which decides what the caller
// needs.
type skillAccess int

const (
	// skillReadAccess covers reads: skill:read on the skill's workspace.
	skillReadAccess skillAccess = iota
	// skillWriteAccess covers anything that changes state, spends money or
	// returns model output based on the skill: skill:write on the skill's
	// workspace, or collective:admin.
	skillWriteAccess
)

// requireSkillAccess resolves the skill's workspace within the caller's
// collective and checks the caller's permission on it. A refusal answers 404,
// the same as a skill that doesn't exist. It writes the response and returns
// ("", false) on refusal or error.
func (s *server) requireSkillAccess(w http.ResponseWriter, r *http.Request, skillID, collectiveID string, access skillAccess) (workspaceID string, ok bool) {
	notFound := func() (string, bool) {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"error": "skill not found in this collective"})
		return "", false
	}
	checkFailed := func(err error) (string, bool) {
		s.logger.Error("skill access check failed", "err", err, "skill", skillID)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "permission check failed"})
		return "", false
	}
	if _, err := uuid.Parse(skillID); err != nil {
		return notFound()
	}
	workspaceID, _, _, _, _, found, err := s.routingCandidates.SkillRoutingState(r.Context(), skillID, collectiveID)
	if err != nil {
		return checkFailed(err)
	}
	if !found {
		return notFound()
	}

	callerID := authctx.PartnerID(r.Context())
	slug := authctx.CollectiveSlug(r.Context())
	permission := "skill:read"
	if access == skillWriteAccess {
		permission = "skill:write"
	}
	allowed, err := s.perms.HasPermission(r.Context(), slug, callerID, permission, "workspace", workspaceID)
	if err != nil {
		return checkFailed(err)
	}
	if !allowed && access == skillWriteAccess {
		allowed, err = s.perms.HasPermission(r.Context(), slug, callerID, "collective:admin", "collective", collectiveID)
		if err != nil {
			return checkFailed(err)
		}
	}
	if !allowed {
		return notFound()
	}
	return workspaceID, true
}
