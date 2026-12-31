package main

// The one way an agent is run. POST /v1/interactions, Concierge confirmations,
// owner approval, forum mentions and skill listings all take the access,
// approval and runtime rules from here.

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/onboarding"
)

const (
	accessLevelBounded = "bounded"
	reasonBoundedOnly  = "bounded access allows probe only"
	// reasonNotTakingRequests does not say why the owner cannot be asked.
	reasonNotTakingRequests = "this agent is not taking requests at the moment"
)

// levelAllows reports whether an allowed caller's access level covers the
// engagement: a bounded grant allows probe only, the other levels allow all.
func levelAllows(accessLevel, engagement string) bool {
	return accessLevel != accessLevelBounded || engagement == "probe"
}

// needsOwnerApproval reports whether a run waits for the agent's owner (FR31,
// ADR-0054). A collective-owned agent has no single owner to ask (ADR-0094).
func needsOwnerApproval(agent registryAgent) bool {
	return agent.RequiresApproval && agent.OwnerScope != "collective"
}

// agentRun is one invocation of an agent. SkillsContext, when set, is the
// already composed skills section; nil composes it here.
type agentRun struct {
	CollectiveID   string
	CollectiveSlug string
	CallerID       string
	RunID          string
	Agent          registryAgent
	Req            apitypes.InteractRequest
	SkillsContext  *string
}

type agentRunResult struct {
	Result     json.RawMessage
	Status     string
	Reason     string
	Safeguards *apitypes.Safeguards
	Usage      *LLMResponse
}

// runAgent runs an agent where it is configured to run: on its Partner-hosted
// runtime (ADR-0026/0038) when it has one, otherwise locally. The caller has
// already applied levelAllows and needsOwnerApproval.
func (s *server) runAgent(ctx context.Context, run agentRun) agentRunResult {
	var out agentRunResult
	if run.Agent.RuntimeURL != "" {
		s.runOnRuntime(ctx, run, &out)
	} else {
		s.runLocally(ctx, run, &out)
	}
	if run.Req.EngagementLevel == "assistant" && out.Status == "ok" {
		// Safety is a Gateway Behaviour, wherever the agent ran (FR35/36/37).
		sg := applySafeguards(run.Agent)
		out.Safeguards = &sg
	}
	return out
}

func (s *server) runOnRuntime(ctx context.Context, run agentRun, out *agentRunResult) {
	runID := run.RunID
	if runID == "" {
		runID = uuid.New().String()
	}
	inv := buildInvokeRequest(run.CollectiveID, run.CollectiveSlug, run.CallerID, "", runID, run.Agent, run.Req)
	ctx, cancel := boundRun(ctx)
	defer cancel()
	ir, status, err := s.runtime.Invoke(ctx, run.Agent.RuntimeURL, inv, 0)
	if err != nil && callerLeft(ctx) {
		// The runtime reports usage only with its answer, so there is none.
		out.Status, out.Result = statusCancelled, cancelledResult(nil)
		return
	}
	if err != nil {
		// Non-2xx outcomes return (status, err) so we record the status; the
		// error is for operator visibility, not the caller.
		s.logger.Warn("partner runtime invoke non-ok", "agent", run.Agent.Name, "status", status, "err", err)
	}
	out.Status = status
	if status != "ok" {
		out.Result, _ = json.Marshal(map[string]any{"error": "partner runtime unavailable", "runtime_status": status})
		return
	}
	testRunSawRuntime(ctx, run.Agent.SystemPrompt)
	out.Result = runtimeResponsePayload(ir, run.Agent.ResponseField)
	// Meter the invocation. Tokens and model come from the runtime's reported
	// usage; key_source=partner because a partner-hosted runtime is
	// partner-borne (ADR-0118 BYOK exclusion). The runtime's self-reported
	// cost_usd is not authoritative spend: it rides in response_payload only.
	out.Usage = &LLMResponse{
		Vendor:    vendorPartnerRuntime,
		Model:     ir.Usage.Model,
		KeySource: keySourcePartner,
		Tokens: LLMTokenUsage{
			Input:  ir.Usage.InputTokens,
			Output: ir.Usage.OutputTokens,
			Total:  ir.Usage.InputTokens + ir.Usage.OutputTokens,
		},
	}
}

func (s *server) runLocally(ctx context.Context, run agentRun, out *agentRunResult) {
	agent := run.Agent
	// One enabled-skills fetch serves injection, hint verification and the
	// routing tier below (#529).
	ctx = withEnabledSkillsMemo(ctx)
	// ADR-0138: compose the agent's enabled Sovereign skills into a delimited
	// system section, resolved live (collective cap, fail-closed). Empty when
	// the agent has no injectable skills.
	var skillsContext string
	if run.SkillsContext != nil {
		skillsContext = *run.SkillsContext
	} else {
		skillsContext = s.composeSkillsContext(ctx, agent.ID, run.CollectiveSlug)
	}
	// ADR-0159 slice 2 (#504): a caller-proposed primary-skill hint, VERIFIED
	// against the agent's enabled skills before it reaches the resolver.
	primarySkillID := s.verifyPrimarySkillHint(ctx, agent.ID, run.Req.PrimarySkillID)
	if agent.Name == "onboarding-guide" {
		level := onboarding.Progress(ctx, s.db, run.CollectiveID, run.CallerID)
		if s.llm.Available() && agent.SystemPrompt != "" {
			augmented := agent
			augmented.SystemPrompt = agent.SystemPrompt + onboarding.ProgressHint(level)
			resolved := s.resolveLLM(ctx, augmented, run.CollectiveID, run.CallerID, primarySkillID)
			testRunSaw(ctx, agent.SystemPrompt, resolved)
			out.Result, out.Status, out.Usage = invokeAgent(ctx, s.llm, s.logger, augmented, run.Req.Payload, resolved, skillsContext)
		} else {
			out.Result, out.Status = onboarding.InvokeCanned(level, agent.ResponseField)
		}
		return
	}
	resolved := s.resolveLLM(ctx, agent, run.CollectiveID, run.CallerID, primarySkillID)
	testRunSaw(ctx, agent.SystemPrompt, resolved)
	out.Result, out.Status, out.Usage = invokeAgent(ctx, s.llm, s.logger, agent, run.Req.Payload, resolved, skillsContext)
	// The result goes to the caller, so it is worded for them.
	out.Result, out.Reason = s.explainSetupGap(ctx, agent, run.CollectiveID, run.CollectiveSlug, run.CallerID, resolved, out.Result, out.Status)
}
