// S4 description-improvement handler (ADR-0142). Kept in its own file so the
// skillspec import doesn't pollute the main silver file.
package main

import (
	"encoding/json"
	"net/http"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/libs/skillspec"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// descriptionPreflight runs skillspec.Advise against a loaded skill and returns
// advisory hint strings. Used as a free pre-gate before queuing a Silver run.
func descriptionPreflight(sk evalSkillData) []string {
	var fmMap map[string]any
	_ = json.Unmarshal(sk.Frontmatter, &fmMap)
	findings := skillspec.Advise(sk.Name, fmMap, []byte(sk.Body))
	var hints []string
	for _, f := range findings {
		hints = append(hints, f.Message)
	}
	return hints
}

// handleImproveDescription drafts 2–3 improved description candidates for a
// skill, each scored by the trigger judge, returned ranked by trigger score.
// Metered (Partner-billed LLM call per candidate batch).
//
// POST /v1/skills/{id}/description/improve
func (s *server) handleImproveDescription(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	skillID := r.PathValue("id")
	if _, err := uuid.Parse(skillID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid skill id"})
		return
	}
	if _, ok := s.requireSkillAccess(w, r, skillID, collectiveID, skillWriteAccess); !ok {
		return
	}

	sk, ok := s.evalLoader.loadSkillForEval(r.Context(), skillID, collectiveID)
	if !ok {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"error": "skill not found in this collective"})
		return
	}

	var fm struct {
		Description string `json:"description"`
	}
	_ = json.Unmarshal(sk.Frontmatter, &fm)

	// Run skillspec.Advise to surface known issues with the current description.
	var fmMap map[string]any
	_ = json.Unmarshal(sk.Frontmatter, &fmMap)
	findings := skillspec.Advise(sk.Name, fmMap, []byte(sk.Body))
	var hints []string
	for _, f := range findings {
		hints = append(hints, f.Message)
	}

	harness := registryAgent{
		Name:          "skill-description-improver",
		OwnerPartner:  callerID,
		SystemPrompt:  "You are an expert at writing skill descriptions for AI agents. Reply only with the requested JSON.",
		ResponseField: "answer",
	}
	resolved := s.resolveLLM(r.Context(), harness, collectiveID, callerID, "")

	// One metered call: draft candidates.
	draftPrompt := improveCandidatesPrompt(sk.Name, fm.Description, hints, sk.Body)
	payload, _ := json.Marshal(map[string]string{"query": draftPrompt})
	respBody, status, llmResp := invokeAgent(r.Context(), s.llm, s.logger, harness, payload, resolved, "")
	if llmResp != nil {
		s.emitEvalLLMUsage(r.Context(), collectiveID, callerID, skillID, "silver", llmResp)
	}
	var reply string
	if status == "ok" {
		reply = extractEvalText(respBody, "answer")
	}
	candidates := parseImproveCandidates(reply)
	if len(candidates) == 0 {
		httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"error": "model did not return any candidate descriptions"})
		return
	}

	type candidate struct {
		Description string `json:"description"`
	}
	out := make([]candidate, len(candidates))
	for i, c := range candidates {
		out[i] = candidate{Description: c}
	}

	httpx.RespondJSON(w, http.StatusOK, map[string]any{
		"candidates":   out,
		"advice_hints": hints,
	})
}
