// External judge endpoint (issue #507, part of #382/ADR-0177's follow-on).
//
// ADR-0177's agent evals dispatch the real agent leg AND the judge leg
// in-process (the worker calls runJudgeCall directly — agent_eval_worker.go).
// The concierge front-door journey suite (#507) can't do that: its harness
// drives the real /v1/chat HTTP surface from outside the gateway process (a
// bash/python runner, patterned on the e2e chapters, not a Go worker), so it
// has no in-process seam to call. This file is the thin HTTP seam that lets
// such an external harness reuse the EXACT SAME single-leg judge machinery
// ADR-0177 built (agentJudgePrompt/parseSingleJudge/evals.JudgeVerdict) instead of
// standing up a second judge-prompt implementation. One metered call per
// request — billed source='eval', eval_kind=<caller-supplied, defaults to
// "external">, no agent_id (the caller isn't grading a registry agent).
package main

import (
	"encoding/json"
	"net/http"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// judgeTextRequest is the external-judge request body: one case's
// expected_output + assertions, graded against one real output the harness
// already captured.
type judgeTextRequest struct {
	ExpectedOutput string   `json:"expected_output"`
	Assertions     []string `json:"assertions"`
	Output         string   `json:"output"`
	// EvalKind attributes the metered spend (llm_usage.eval_kind) to the
	// calling harness — e.g. "concierge_journey" — defaults to "external".
	EvalKind string `json:"eval_kind,omitempty"`
}

// judgeTextResponse mirrors singleJudgeResponse — Judged is false when the
// model reply couldn't be parsed as the expected verdicts JSON, distinguishing
// "the judge said no" from "the judge call didn't produce usable output".
type judgeTextResponse struct {
	Verdicts []evals.JudgeVerdict `json:"verdicts"`
	Judged   bool                 `json:"judged"`
}

// handleJudgeExternal grades one already-captured output against a set of
// assertions for a caller OUTSIDE the gateway process (ADR-0177's
// agentJudgePrompt/parseSingleJudge, reused unchanged — only the HTTP seam +
// metering attribution are new).
//
// POST /v1/evals/judge
func (s *server) handleJudgeExternal(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "no caller identity"})
		return
	}
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	var req judgeTextRequest
	if r.Body == nil || json.NewDecoder(r.Body).Decode(&req) != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if len(req.Assertions) == 0 {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "assertions required"})
		return
	}
	if req.Output == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "output required"})
		return
	}
	kind := req.EvalKind
	if kind == "" {
		kind = "external"
	}

	// Same neutral judge persona ADR-0177 uses for the agent-eval judge leg —
	// it never answers a case, only grades one (agentEvalHarnessPrompt).
	harness := registryAgent{
		Name:          "external-eval-judge",
		OwnerPartner:  callerID,
		SystemPrompt:  agentEvalHarnessPrompt,
		ResponseField: "answer",
	}
	resolved := s.resolveLLM(r.Context(), harness, collectiveID, callerID, "")
	prompt := agentJudgePrompt(evalCase{ExpectedOutput: req.ExpectedOutput, Assertions: req.Assertions}, req.Output)
	payload, _ := json.Marshal(map[string]string{"query": prompt})
	body, status, resp := invokeAgent(r.Context(), s.llm, s.logger, harness, payload, resolved, "")
	if resp != nil {
		// Reuses skill_eval.go's shared eval-spend sink (ADR-0117) — skill_id left
		// empty since this judge call isn't grading a skill or a registry agent.
		s.emitEvalLLMUsage(r.Context(), collectiveID, callerID, "", "", kind, resp)
	}
	if status != "ok" {
		httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"error": "judge dispatch failed"})
		return
	}
	reply := extractEvalText(body, "answer")
	verdicts, judged := parseSingleJudge(reply)
	httpx.RespondJSON(w, http.StatusOK, judgeTextResponse{Verdicts: verdicts, Judged: judged})
}
