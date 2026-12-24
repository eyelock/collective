// Package safeguards previews the AI declaration, guidance disclaimer,
// source attribution, and escalation path (FR35/36/37) the gateway attaches
// to an assistant reply from a given agent.
//
// Agent/AccessResolver/AccessResult are narrow, locally-defined mirrors of
// package main's registryAgent/accessResolver/registryAccessResponse (which
// carry much more than safeguards needs — LLM dispatch fields, runtime
// fields, approval fields) — main.go's composition root adapts between them.
package safeguards

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// ErrAgentNotFound signals a resolve miss or a denied access decision —
// callers must not distinguish the two (NFR10 silent denial).
var ErrAgentNotFound = errors.New("agent not found")

// Agent is the narrow agent shape safeguards needs.
type Agent struct {
	ID            string
	Name          string
	OwnerPartner  string
	OwnerUsername string
	// OwnerScope is 'partner' or 'collective' (ADR-0094). A collective-owned
	// agent has no OwnerPartner or OwnerUsername.
	OwnerScope string
}

// AccessResolver resolves agent metadata + the caller's ACL decision in one
// hop, mirroring package main's accessResolver.
type AccessResolver interface {
	ResolveAccess(ctx context.Context, collectiveSlug, agentID, callerID string) (agent Agent, allowed bool, err error)
}

// Deps holds exactly the dependencies the safeguards handler needs.
type Deps struct {
	Registry AccessResolver
	Logger   *slog.Logger
}

// ApplySafeguards constructs the apitypes.Safeguards block for an assistant
// interaction. Pure function — depends only on the agent record. The
// gateway is the sole producer; no agent code path can bypass this.
func ApplySafeguards(agent Agent) apitypes.Safeguards {
	if agent.OwnerScope == ownerScopeCollective {
		return collectiveSafeguards(agent)
	}
	owner := agent.OwnerUsername
	if owner == "" {
		owner = agent.OwnerPartner
	}
	return apitypes.Safeguards{
		AIDeclaration: fmt.Sprintf(
			"This response is from an AI agent operated by %s, not from %s directly.",
			owner, owner),
		GuidanceDisclaimer: fmt.Sprintf(
			"This is general guidance only and does not constitute professional advice. For professional advice, request a consultancy engagement with %s.",
			owner),
		SourceAttribution: apitypes.SafeguardAttribution{
			Agent:         agent.Name,
			OwnerPartner:  agent.OwnerPartner,
			OwnerUsername: agent.OwnerUsername,
		},
		EscalationPath: apitypes.SafeguardEscalation{
			Method:      "consultancy",
			AgentID:     agent.ID,
			Description: fmt.Sprintf("Request a consultancy engagement with %s for personalised guidance.", owner),
		},
	}
}

const ownerScopeCollective = "collective"

// collectiveSafeguards is the block for an agent the collective owns. There is
// no owner to name, and only an agent's owner can take on a consultancy
// engagement, so none is offered.
func collectiveSafeguards(agent Agent) apitypes.Safeguards {
	return apitypes.Safeguards{
		AIDeclaration:      "This response is from an AI agent run by the collective, not by a person.",
		GuidanceDisclaimer: "This is general guidance only and does not constitute professional advice.",
		SourceAttribution: apitypes.SafeguardAttribution{
			Agent:      agent.Name,
			OwnerScope: ownerScopeCollective,
		},
		EscalationPath: apitypes.SafeguardEscalation{
			Method:      "none",
			AgentID:     agent.ID,
			Description: "The collective runs this agent, so there is no individual owner to request a consultancy engagement with.",
		},
	}
}

// HandleAgentSafeguards returns the safeguards block the gateway would attach to
// an assistant reply from this agent — the AI declaration, guidance disclaimer,
// source attribution, and escalation path (FR35/36/37). It resolves the agent
// through the same ResolveAccess hop the hot path uses and runs ApplySafeguards
// verbatim, so the preview is the authoritative envelope, not a re-derivation
// that could drift. No agent is invoked; no outbox event is emitted.
//
// NFR10 (silent denial): a caller who cannot access the agent gets the same 404
// as a non-existent agent — the preview must not leak which agents exist.
//
//	@Summary      Preview agent safeguards
//	@Description  Returns the AI declaration, guidance disclaimer, source attribution, and escalation path for an agent (FR35/36/37). No agent is invoked.
//	@Tags         interactions
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Agent UUID"
//	@Success      200  {object}  apitypes.Safeguards
//	@Failure      404  {object}  map[string]string
//	@Router       /v1/agents/{id}/safeguards [get]
func (d *Deps) HandleAgentSafeguards(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity in context"})
		return
	}
	if _, err := uuid.Parse(callerID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "partner_id claim is not a valid UUID"})
		return
	}
	agentID := r.PathValue("id")
	if _, err := uuid.Parse(agentID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "agent_id is not a valid UUID"})
		return
	}
	collectiveSlug := authctx.CollectiveSlug(r.Context())

	agent, allowed, err := d.Registry.ResolveAccess(r.Context(), collectiveSlug, agentID, callerID)
	if err != nil {
		if errors.Is(err, ErrAgentNotFound) {
			httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "agent not found"})
			return
		}
		d.Logger.Error("registry resolve failed", "err", err)
		httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "registry unreachable"})
		return
	}
	if !allowed {
		// NFR10: denial is indistinguishable from non-existence.
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "agent not found"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, ApplySafeguards(agent))
}
