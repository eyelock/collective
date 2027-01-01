// The one permission check every /v1/skills/{id}/... route shares, and
// draft-from-transcript when it adds to an existing skill.
package main

import (
	"context"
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
	// workspace, or collective:admin. A skill in the collective-owned workspace
	// needs agent:manage_collective instead, as in the registry (ADR-0134).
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

	allowed, err := s.hasSkillAccess(r.Context(), workspaceID, collectiveID, access)
	if err != nil {
		return checkFailed(err)
	}
	if !allowed {
		return notFound()
	}
	return workspaceID, true
}

func (s *server) hasSkillAccess(ctx context.Context, workspaceID, collectiveID string, access skillAccess) (bool, error) {
	callerID := authctx.PartnerID(ctx)
	slug := authctx.CollectiveSlug(ctx)
	// An evals token is for running evals, so it reads a skill's runs only for a
	// member who may run them (ADR-0198).
	if _, byToken := authctx.EvalsToken(ctx); byToken {
		access = skillWriteAccess
	}
	if access == skillReadAccess {
		return s.perms.HasPermission(ctx, slug, callerID, "skill:read", "workspace", workspaceID)
	}
	return s.skillWritable(ctx, workspaceID, collectiveID, func(permission, scopeType, scopeID string) (bool, error) {
		return s.perms.HasPermission(ctx, slug, callerID, permission, scopeType, scopeID)
	})
}

// skillWritable is the write rule for a skill in this workspace, for whichever
// member the given permission check answers for.
func (s *server) skillWritable(ctx context.Context, workspaceID, collectiveID string,
	has func(permission, scopeType, scopeID string) (bool, error),
) (bool, error) {
	scope, err := s.routingCandidates.WorkspaceOwnerScope(ctx, workspaceID, collectiveID)
	if err != nil {
		return false, err
	}
	if scope == "collective" {
		return has("agent:manage_collective", "collective", collectiveID)
	}
	allowed, err := has("skill:write", "workspace", workspaceID)
	if err != nil || allowed {
		return allowed, err
	}
	return has("collective:admin", "collective", collectiveID)
}
