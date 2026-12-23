// Concierge system-prompt "Improve" / "Import from bio" (ADR-0167 §1).
//
// Reuses the Skills IDE Silver-tier improve pattern (skill_silver_improve.go)
// — one metered LLM call drafting candidates, user-triggered only, never
// automatic. Unlike the skill-description version, candidates are returned
// UNRANKED: there's no trigger-judge equivalent for "good Concierge steering
// text" (no eval corpus to score against), so a fake ranking would just
// dress up an opinion as a score.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// improveConciergePromptPrompt asks the LLM to distil a Partner's bio into
// 2-3 candidate Concierge system prompts — operationally useful steering
// text (role/domain, working style, what they want from the Concierge)
// rather than the marketplace-facing prose a bio is written for.
func improveConciergePromptPrompt(bio string) string {
	var b strings.Builder
	b.WriteString("You are helping a person distil their own bio into instructions for their AI Concierge — a short system-prompt section that tells the Concierge how to treat and steer conversations with them.\n\n")
	fmt.Fprintf(&b, "Their bio:\n  %s\n\n", bio)
	b.WriteString("Write 3 candidate Concierge system-prompt sections. Each must:\n")
	b.WriteString("- Extract operationally useful signal (role/domain, working style, what they typically want) — not just restate the bio\n")
	b.WriteString("- Be written as second-person instructions to the Concierge (e.g. \"This Partner is...\")\n")
	b.WriteString("- Stay under 400 characters\n\n")
	b.WriteString("Reply with ONLY this JSON, no prose:\n")
	b.WriteString(`{"candidates":["candidate 1","candidate 2","candidate 3"]}`)
	return b.String()
}

// POST /v1/me/concierge-settings/improve
func (s *server) handleImproveConciergePrompt(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}

	settings, err := s.conciergeSettings.Get(r.Context(), authctx.Token(r.Context()))
	if err != nil {
		httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"error": "could not read your profile bio"})
		return
	}
	if strings.TrimSpace(settings.Bio) == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "set a bio on your Profile tab first — there's nothing to import from yet"})
		return
	}

	harness := registryAgent{
		Name:          "concierge-prompt-improver",
		OwnerPartner:  callerID,
		SystemPrompt:  "You are an expert at distilling a person's bio into steering instructions for an AI assistant. Reply only with the requested JSON.",
		ResponseField: "answer",
	}
	resolved := s.resolveLLM(r.Context(), harness, collectiveID, callerID, "")

	payload, err := json.Marshal(map[string]string{"query": improveConciergePromptPrompt(settings.Bio)})
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}
	body, status, llmResp := invokeAgent(r.Context(), s.llm, s.logger, harness, payload, resolved, "")
	if llmResp != nil {
		s.emitConciergeImproveUsage(r.Context(), collectiveID, callerID, llmResp)
	}
	if status != "ok" {
		httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"error": "model did not respond — try again in a moment"})
		return
	}

	reply := extractEvalText(body, "answer")
	candidates := parseImproveCandidates(reply)
	if len(candidates) == 0 {
		httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"error": "model did not return any candidates"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]any{"candidates": candidates})
}

// emitConciergeImproveUsage records the metered "Improve" LLM call to the
// llm.usage ledger (ADR-0117 §4) — source "gateway" like emitLLMUsage, but
// with no interaction_id/agent_id: this isn't an agent invocation, it's a
// one-off utility call, and both fields are nullable soft refs for exactly
// this case. owner_partner follows the caller (they alone bear this cost).
func (s *server) emitConciergeImproveUsage(ctx context.Context, collectiveID, callerID string, usage *LLMResponse) {
	id := uuid.New().String()
	payload := map[string]any{
		"outbox_id":          id,
		"collective_id":      collectiveID,
		"source":             "gateway",
		"vendor":             usage.Vendor,
		"model":              usage.Model,
		"key_source":         usage.KeySource,
		"input_tokens":       usage.Tokens.Input,
		"cache_write_tokens": usage.Tokens.CacheWrite,
		"cache_read_tokens":  usage.Tokens.CacheRead,
		"output_tokens":      usage.Tokens.Output,
		"caller_partner":     callerID,
		"owner_partner":      callerID,
		"occurred_at":        time.Now().UTC().Format(time.RFC3339Nano),
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		s.logger.Error("concierge-improve llm.usage marshal failed", "err", err)
		return
	}
	if err := s.outbox.InsertOutbox(ctx, id, collectiveID, "llm.usage", payloadJSON); err != nil {
		s.logger.Error("concierge-improve llm.usage emit failed", "err", err)
	}
}
