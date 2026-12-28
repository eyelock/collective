package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
)

// agentIdentityPreamble grounds the model in its platform identity: which
// agent it is, who operates it, and the escalation path to that Partner.
// Without it the model only sees the owner-authored prompt and denies any
// connection to its owner when asked. Empty when no username is known —
// never surface the partner UUID.
func agentIdentityPreamble(agent registryAgent) string {
	if agent.OwnerUsername == "" {
		return ""
	}
	o := agent.OwnerUsername
	return fmt.Sprintf("You are %q, an AI agent on the Collective, built and operated by the Partner %s. You answer on %s's behalf. If the asker wants to reach %s personally, or needs more than you can give, tell them they can continue this exchange as a review with %s or request a consultancy engagement for personal, professional attention. You cannot contact %s or anyone else and cannot start those actions yourself — the asker starts them from the controls on this page, so never promise to pass anything on or that %s will be in touch.\n\n", agent.Name, o, o, o, o, o, o)
}

// invokeAgent dispatches an agent invocation — LLM when available, canned
// otherwise. The third return is the structured LLM usage (ADR-0117), non-nil
// only when the model was actually called; callers pass it to emitOutbox to
// emit the paired llm.usage ledger event. nil on the canned/no-LLM paths.
//
// resolved (ADR-0119 §3) carries the resolved vendor/model/key + key_source for
// this caller. When nil, the platform-key path is used (the default + the unit
// tests). A resolved honestErr (a configured vendor with no usable key) fails
// the invoke honestly — never the canned reply (§6).
// skillsContext (ADR-0138) is the composed Sovereign-skills section, passed
// SEPARATELY from the persona so it lands as a distinct system block — never
// concatenated into the owner-authored SystemPrompt (ADR-0062). Empty when the
// agent has no injectable skills.
func invokeAgent(ctx context.Context, llm *LLMClient, logger *slog.Logger, agent registryAgent, payload json.RawMessage, resolved *resolvedLLM, skillsContext string) (json.RawMessage, string, *LLMResponse) {
	field := agent.ResponseField
	if field == "" {
		field = "answer"
	}
	if resolved != nil && resolved.honestErr != "" {
		body, _ := json.Marshal(map[string]any{"error": resolved.honestErr})
		return body, "error", nil
	}
	// A call runs when there's a system prompt AND a usable key — the resolved
	// key (BYOK/collective/platform) or, on the nil/platform path, Available().
	haveKey := (resolved != nil && llm.canCall(resolved.Vendor, resolved.APIKey)) || (resolved == nil && llm.Available())
	if haveKey && agent.SystemPrompt != "" {
		ctx, cancel := boundRun(ctx)
		defer cancel()
		userMsg := extractUserMessage(payload)
		if userMsg == "" {
			userMsg = "Please respond per your system instructions."
		}
		systemPrompt := agentIdentityPreamble(agent) + agent.SystemPrompt

		var resp *LLMResponse
		var err error
		// isPlatformKeyCall: whether THIS call spends the platform's own key —
		// the collective-level-infra case #374 alerts on, as opposed to a
		// partner's own BYOK/collective key misbehaving (that partner's problem,
		// never the operator's page).
		isPlatformKeyCall := resolved == nil || resolved.KeySource == "" || resolved.KeySource == keySourcePlatform
		ts := agentToolSource(agent)
		if resolved != nil {
			req := LLMRequest{
				Model:         resolved.Model,
				APIKey:        resolved.APIKey,
				SystemPrompt:  systemPrompt,
				SkillsContext: skillsContext,
				UserMessage:   userMsg,
				MaxTokens:     defaultMaxTokens,
			}
			if ts != nil {
				resp, err = runToolLoop(ctx, func(c context.Context, r LLMRequest) (*LLMResponse, error) {
					return llm.dispatch(c, resolved.Vendor, r)
				}, req, ts)
			} else {
				resp, err = llm.dispatch(ctx, resolved.Vendor, req)
			}
			if resp != nil { // also a partial response from a failed loop
				stamp := func(r *LLMResponse) {
					r.KeySource = resolved.KeySource
					// ADR-0159 slice 1 (issue #500) — the resolver's trace, set only
					// when the skill-routing tier actually chose this dispatch.
					r.RoutedSkillID = resolved.RoutedSkillID
					r.RoutingEvalID = resolved.RoutingEvalID
					r.RoutingDial = resolved.RoutingDial
					r.CounterfactualVendor = resolved.CounterfactualVendor
					r.CounterfactualModel = resolved.CounterfactualModel
				}
				stamp(resp)
				for i := range resp.Calls {
					stamp(&resp.Calls[i])
				}
			}
		} else if ts != nil && llm.Available() {
			req := LLMRequest{
				Model:         llm.Model,
				APIKey:        llm.APIKey,
				SystemPrompt:  systemPrompt,
				SkillsContext: skillsContext,
				UserMessage:   userMsg,
				MaxTokens:     defaultMaxTokens,
			}
			resp, err = runToolLoop(ctx, func(c context.Context, r LLMRequest) (*LLMResponse, error) {
				return llm.dispatch(c, llm.platformVendor(), r)
			}, req, ts)
			if resp != nil { // also a partial response from a failed loop
				resp.KeySource = keySourcePlatform
				for i := range resp.Calls {
					resp.Calls[i].KeySource = keySourcePlatform
				}
			}
		} else {
			resp, err = llm.Complete(ctx, systemPrompt, skillsContext, userMsg)
		}
		// The caller left during a model call. Not a failure of the key or the
		// provider, and never a canned reply.
		if err != nil && callerLeft(ctx) {
			done := partialUsage(resp)
			return cancelledResult(done), statusCancelled, done
		}
		if isPlatformKeyCall {
			vendor := llm.platformVendor()
			if resolved != nil {
				vendor = resolved.Vendor
			}
			llm.noteProviderPlatformResult(vendor, err)
		}
		if err != nil {
			// Fail honest for a configured (BYOK/collective) key — never the
			// canned reply nor a platform-key descent (ADR-0119 §6); that would
			// hide the misconfig and risk surprise platform spend. The platform
			// path keeps the long-standing canned fallback (no surprise spend).
			if resolved != nil && resolved.KeySource != "" && resolved.KeySource != keySourcePlatform {
				logger.Warn("configured LLM key failed; failing honest", "agent", agent.Name, "vendor", resolved.Vendor, "key_source", resolved.KeySource, "err", err)
				body, _ := json.Marshal(map[string]any{"error": fmt.Sprintf("The %s key configured to run this agent isn't working. Whoever set it (the owner, or a collective admin) needs to check it.", resolved.Vendor)})
				return body, "error", partialUsage(resp)
			}
			logger.Warn("llm call failed; falling back to canned", "agent", agent.Name, "err", err)
			body, status := invokeAgentCanned(agent.Name, field)
			return body, status, partialUsage(resp)
		}
		out := map[string]any{
			field:    resp.Text,
			"model":  resp.Model,
			"tokens": resp.Tokens,
		}
		// The interaction record covers every model call of a tool loop.
		if calls := callSummaries(resp); calls != nil {
			out["calls"] = calls
		}
		body, _ := json.Marshal(out)
		return body, "ok", resp
	}
	body, status := invokeAgentCanned(agent.Name, field)
	return body, status, nil
}

// invokeAgentCanned returns a hard-coded response for agents without a system_prompt.
func invokeAgentCanned(name, field string) (json.RawMessage, string) {
	switch name {
	case "tell-me-a-joke":
		body, _ := json.Marshal(map[string]string{field: "Why do programmers prefer dark mode? Because light attracts bugs."})
		return body, "ok"
	case "tell-me-a-secret":
		body, _ := json.Marshal(map[string]string{field: "The collective started as a shared notebook on a kitchen table."})
		return body, "ok"
	case "concierge":
		body, _ := json.Marshal(map[string]string{field: "I'm the collective's front door. Browse Discover to see the agents Partners have published, ask one of them a question, or open a review for something deeper — tell me what you're working on and I'll point you the right way. (I'm running without a language model just now, so this is a standing reply rather than a tailored one.)"})
		return body, "ok"
	case "pick-me-some-music":
		// A canned fallback, like the three demo agents above — needed so the
		// #502 end-to-end reachability guard (an ordinary member reaching a
		// collective:full agent) runs keyless in dev/CI, not just when a real
		// LLM key happens to be configured.
		body, _ := json.Marshal(map[string]string{field: "Since I don't have a language model to hand right now, here's a standing pick: something with a driving 4/4 and a long, patient build — classic late-night selector territory."})
		return body, "ok"
	default:
		// A real agent resolves through the registry before it ever reaches
		// here, so it EXISTS — never claim "unknown agent" (the lie the
		// probeAgent twin taught us reads as the agent not existing). This is
		// the no-key / no-system-prompt fallback for a real agent: say so
		// honestly. The three demo agents above keep their canned content.
		body, _ := json.Marshal(map[string]string{"error": "This agent can't run right now — it has no instructions configured, or no language model is available."})
		return body, "error"
	}
}

// probeResponse is the capability-probe signal returned to the Concierge.
type probeResponse struct {
	CanHandle  bool    `json:"can_handle"`
	Confidence float64 `json:"confidence"`
	Reason     string  `json:"reason"`
}

// probeAgent returns a can-handle signal without invoking the agent (FR20). The
// three founding demo agents get tuned keyword signals; every other agent is a
// real registered agent (it already resolved through the registry) whose true
// capability is the interact call — so probe must NOT veto it. Passing the whole
// resolved agent (not just its name) is what lets probe tell a real agent apart
// from a genuinely non-existent one: the old name-only stub returned
// "unknown agent" for EVERY agent outside the demo three, which made the
// Concierge declare real agents (e.g. pick-me-some-music) off-limits.
func probeAgent(agent registryAgent, payload json.RawMessage) (json.RawMessage, string) {
	var hint struct {
		Query    string `json:"query"`
		Question string `json:"question"`
		Topic    string `json:"topic"`
	}
	_ = json.Unmarshal(payload, &hint)
	text := strings.ToLower(hint.Query + " " + hint.Question + " " + hint.Topic)

	var resp probeResponse
	switch agent.Name {
	case "tell-me-a-joke":
		if containsAny(text, "joke", "funny", "humor", "humour", "laugh") {
			resp = probeResponse{CanHandle: true, Confidence: 0.9, Reason: "specialises in programmer-flavoured jokes"}
		} else {
			resp = probeResponse{CanHandle: true, Confidence: 0.3, Reason: "can return a generic joke regardless of topic"}
		}
	case "tell-me-a-secret":
		if containsAny(text, "secret", "private", "confidential", "hidden", "history") {
			resp = probeResponse{CanHandle: true, Confidence: 0.9, Reason: "specialises in revealing the collective's origin secrets"}
		} else {
			resp = probeResponse{CanHandle: false, Confidence: 0.2, Reason: "not specialised for this topic"}
		}
	case "onboarding-guide":
		if containsAny(text, "onboard", "first", "start", "begin", "next step", "what next", "what's next", "stuck", "help") {
			resp = probeResponse{CanHandle: true, Confidence: 0.9, Reason: "walks new Partners through workspace -> agent -> publish"}
		} else {
			resp = probeResponse{CanHandle: false, Confidence: 0.1, Reason: "onboarding helper; ask me when you're stuck on getting started"}
		}
	default:
		// A real registered agent runs via an LLM system prompt or a Partner
		// runtime — it can ATTEMPT any request, and interact is the real signal.
		// Default optimistic so probe never blocks a reachable agent. Only an
		// agent with no way to run at all stays a hard no.
		if agent.SystemPrompt != "" || agent.RuntimeURL != "" {
			resp = probeResponse{CanHandle: true, Confidence: 0.5, Reason: "registered agent — will attempt the request"}
			body, _ := json.Marshal(resp)
			return body, "ok"
		}
		resp = probeResponse{CanHandle: false, Confidence: 0.0, Reason: agentNotSetUp}
		body, _ := json.Marshal(resp)
		return body, "error"
	}
	body, _ := json.Marshal(resp)
	return body, "ok"
}

func containsAny(haystack string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(haystack, n) {
			return true
		}
	}
	return false
}

func validEngagementLevel(s string) bool {
	switch strings.ToLower(s) {
	case "probe", "assistant", "question", "review", "consultancy", "discussion":
		return true
	}
	return false
}

// partialUsage is what a failed answer hands back so its paid-for model calls
// still reach the ledger (collective #989): the loop's calls made before the
// failure, or nil when there were none (a single-shot failure spent nothing).
func partialUsage(resp *LLMResponse) *LLMResponse {
	if resp == nil || len(resp.Calls) == 0 {
		return nil
	}
	return resp
}
