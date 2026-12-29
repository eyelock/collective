// Capture-from-use (ADR-0158, S5) — the retention half of the authoring↔capture
// loop ADR-0133 names. A Partner in a live concierge conversation can turn that
// exchange into skill knowledge two ways: draft a brand-new SKILL.md from the
// transcript ("new"), or draft a short gotcha/correction addendum for a skill
// they already own ("append"). Both are one metered LLM call, modelled directly
// on handleSuggestEvals (skill_silver.go) — same resolveLLM → invokeAgent →
// emit-usage shape, same "nothing is saved here" contract as evals/suggest. The
// web layer owns persistence (create-and-redirect for new; a human-reviewed,
// never-auto-saved edit for append).
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// handleDraftFromTranscript drafts skill content from a concierge transcript.
// Metered (Partner-billed) via the eval source bucket with eval_kind="capture"
// (ADR-0158) — billed exactly like eval-suggest (ADR-0140). Nothing is
// persisted here: the reply is a draft the Partner reviews before any save.
//
// POST /v1/skills/draft-from-transcript
// body: {"transcript": string, "mode": "new"|"append", "skill_id"?: string}
// resp: {"content": string}  — a full SKILL.md for "new"; an addendum for "append"
func (s *server) handleDraftFromTranscript(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}

	var body struct {
		Transcript string `json:"transcript"`
		Mode       string `json:"mode"`
		SkillID    string `json:"skill_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	body.Transcript = strings.TrimSpace(body.Transcript)
	if body.Transcript == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "transcript is required"})
		return
	}

	// skillID is threaded into the usage emit so capture spend is queryable
	// per-skill for "append"; it stays empty for "new" (no skill exists yet →
	// NULL skill_id, the same shape the ledger already accepts).
	var prompt, skillID string
	switch body.Mode {
	case "new":
		prompt = draftSkillPrompt(body.Transcript)
	case "append":
		if _, err := uuid.Parse(body.SkillID); err != nil {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "append mode requires a valid skill_id"})
			return
		}
		if _, ok := s.requireSkillAccess(w, r, body.SkillID, collectiveID, skillWriteAccess); !ok {
			return
		}
		sk, ok := s.evalLoader.loadSkillForEval(r.Context(), body.SkillID, collectiveID)
		if !ok {
			httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"error": "skill not found in this collective"})
			return
		}
		skillID = sk.ID
		prompt = draftAddendumPrompt(sk, body.Transcript)
	default:
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": `mode must be "new" or "append"`})
		return
	}

	harness := registryAgent{
		Name:          "skill-capture-drafter",
		OwnerPartner:  callerID, // bill + model-resolve to the triggering Partner
		SystemPrompt:  "You turn real working conversations into reusable skill knowledge. Reply only with the requested content — no preamble, no code fences.",
		ResponseField: "answer",
	}
	resolved := s.resolveLLM(r.Context(), harness, collectiveID, callerID, "")
	payload, _ := json.Marshal(map[string]string{"query": prompt})
	respBody, status, llmResp := invokeAgent(r.Context(), s.llm, s.logger, harness, payload, resolved, "")
	if llmResp != nil {
		s.emitCaptureLLMUsage(r.Context(), collectiveID, callerID, skillID, llmResp)
	}
	if status != "ok" {
		httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"error": "could not draft — " + extractEvalError(respBody)})
		return
	}
	content := strings.TrimSpace(extractEvalText(respBody, "answer"))
	if content == "" {
		httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"error": "the model returned nothing usable"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]any{"content": content})
}

// emitCaptureLLMUsage bills a draft-from-transcript call on the eval source
// bucket with eval_kind="capture" (ADR-0158) — the same ledger path as
// eval-suggest (ADR-0140), so capture spend is queryable per-skill/per-kind
// exactly like eval and Gold spend. skillID is empty in "new" mode (no skill
// exists yet) → NULL skill_id.
func (s *server) emitCaptureLLMUsage(ctx context.Context, collectiveID, callerID, skillID string, resp *LLMResponse) {
	s.emitEvalLLMUsage(ctx, collectiveID, callerID, "", skillID, "capture", resp)
}

// draftSkillPrompt asks for a complete SKILL.md about the SUBJECT the Partner
// was asking about — a useful, fillable starter — not a meta-commentary on the
// conversation or on "how to handle a missing answer" (the trap when the
// assistant couldn't answer: the model distils the conversational dynamics
// instead of the topic).
func draftSkillPrompt(transcript string) string {
	return fmt.Sprintf(`A Partner had this conversation with the Collective's assistant and wants to turn its SUBJECT into a reusable skill another agent could load later.

Write a complete SKILL.md: a YAML frontmatter block delimited by --- lines, then a Markdown body.

The frontmatter MUST contain:
  name: a short kebab-case slug naming the SUBJECT (e.g. dinner-ideas), not the conversation
  description: one sentence, so another agent can decide WHEN to apply this skill

CRUCIAL — get the subject right:
- Write the skill ABOUT THE TOPIC the Partner was asking about — the actual subject matter.
- Do NOT write a skill about the conversation itself, and do NOT write a skill about "how to respond when you don't have an answer" or "handling missing content". That is the wrong topic even if the assistant couldn't answer.
- If the assistant had no real answer, that is fine: draft a genuinely useful STARTER skill on that subject the Partner can refine — real, topic-specific section headings and guidance, with clearly-marked places (e.g. "_your preferences here_") for the Partner to fill in their own details.

For example, if the Partner asked for dinner ideas, the skill is about SUGGESTING DINNERS — cuisines, dietary needs, quick vs. elaborate, using what's in the fridge, go-to favourites — never about knowledge-base gaps.

Write the body as instructions to a future agent, not a transcript of who said what.

Conversation:
%s

Reply with ONLY the SKILL.md, starting with the --- frontmatter line. No code fences, no preamble.`, firstN(transcript, 12000))
}

// draftAddendumPrompt asks for JUST a short correction/gotcha to append to an
// existing skill — never a rewrite (ADR-0158: an LLM touching a Partner's
// existing content produces a human-reviewed addendum, not a silent replacement).
func draftAddendumPrompt(sk evalSkillData, transcript string) string {
	var fm struct {
		Description string `json:"description"`
	}
	_ = json.Unmarshal(sk.Frontmatter, &fm)
	return fmt.Sprintf(`A Partner is refining an existing skill after a working conversation surfaced a correction or a new gotcha.

Existing skill name: %s
Existing skill description: %s

Existing skill body:
%s

Conversation that surfaced the correction:
%s

Write a SHORT addendum — a few sentences or a brief bullet list — capturing ONLY the new gotcha or correction, phrased as guidance to a future agent. Do not restate what the skill already says, and do not rewrite the skill. Output just the snippet to append: Markdown, no frontmatter, no code fences, no preamble.`,
		sk.Name, fm.Description, firstN(sk.Body, 4000), firstN(transcript, 8000))
}
