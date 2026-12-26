package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// agentNotSetUp is all a caller who does not own an agent is told when it lacks
// a system prompt or a model key: no vendor, setting or place to set it.
const agentNotSetUp = "This agent is not set up yet."

// explainSetupGap words the failed answer of an agent that is missing its
// system prompt or a model key for this call. It returns the result body to
// send and the message for the response's reason. The owner is told what is
// missing and where to set it; anyone else gets agentNotSetUp. A failure with
// both in place (a vendor outage, a rejected key) keeps the result it came
// with and has no reason.
//
// resolved must be the resolution invokeAgent ran with.
func (s *server) explainSetupGap(ctx context.Context, agent registryAgent, collectiveID, collectiveSlug, callerID string, resolved *resolvedLLM, result json.RawMessage, status string) (json.RawMessage, string) {
	// An agent on a Partner runtime needs neither a prompt nor a key here.
	if status != "error" || resolved == nil || agent.RuntimeURL != "" {
		return result, ""
	}
	noPrompt := agent.SystemPrompt == ""
	noKey := !s.llm.canCall(resolved.Vendor, resolved.APIKey)
	if !noPrompt && !noKey {
		return result, ""
	}
	reason := agentNotSetUp
	if owns, collective := s.callerRunsAgent(ctx, agent, collectiveID, collectiveSlug, callerID); owns {
		reason = setupInstructions(noPrompt, noKey, resolved.Vendor, collective)
	}
	body, _ := json.Marshal(map[string]any{"error": reason})
	return body, reason
}

// callerRunsAgent reports whether the caller is the one who sets this agent up:
// its owning Partner, or for a collective-owned agent (which has none) a
// collective admin. A failed or unavailable permission check reads as no.
func (s *server) callerRunsAgent(ctx context.Context, agent registryAgent, collectiveID, collectiveSlug, callerID string) (owns, collective bool) {
	if agent.OwnerScope != "collective" {
		return agent.OwnerPartner != "" && agent.OwnerPartner == callerID, false
	}
	if s.perms == nil {
		return false, true
	}
	ok, err := s.perms.HasPermission(ctx, collectiveSlug, callerID, "collective:admin", "collective", collectiveID)
	if err != nil {
		s.logger.Warn("collective admin check failed", "err", err, "agent", agent.Name)
		return false, true
	}
	return ok, true
}

// setupInstructions names what is missing and where to set it.
func setupInstructions(noPrompt, noKey bool, vendor string, collective bool) string {
	var parts []string
	if noPrompt {
		page := "on the agent's page, under System prompt"
		if collective {
			page = "on the agent's page in Admin, under System prompt"
		}
		parts = append(parts, fmt.Sprintf("This agent has no system prompt. Add one %s.", page))
	}
	if noKey {
		collectiveKey := "add a collective key in Admin, under Credentials"
		// A Partner's own key pays only for that Partner's calls, so it does
		// not set up a collective-owned agent for everyone.
		where := "Add your own in Settings, under Your API keys, or ask a collective admin to " + collectiveKey + "."
		if collective {
			where = strings.ToUpper(collectiveKey[:1]) + collectiveKey[1:] + "."
		}
		parts = append(parts, fmt.Sprintf("There is no %s model key for this call. %s", vendor, where))
	}
	return strings.Join(parts, " ")
}
