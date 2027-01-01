// Bronze smoke-run eval engine (ADR-0156, S2b). The gateway owns this because it
// already owns the metered agent runtime (ADR-0061/0117), the workspace-key
// decryption, and the ADR-0137 skill injection — a Bronze run is those three
// composed, not a new execution path.
//
// Bronze = the skill passes libs/skillspec (ADR-0081) AND one live smoke run on a
// neutral eval-harness persona, with ONLY the graded skill injected, loads the
// skill and returns a sensible (non-empty, non-error) result. On-demand (the
// Partner clicks Run), billed to them or to the collective (ADR-0156 §4).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/libs/skillspec"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// handleEvalRunSubmit dispatches POST /v1/skills/{id}/evals/runs on the body's
// tier field (ADR-0157 wave 4 — the tier is an attribute of the run being
// created, not a sub-collection). The body is re-wrapped before delegating so
// the tier handlers can still read their own fields (silver's optional model
// pin rides the same body).
//
//	@Summary      Submit an eval run
//	@Description  Body {"tier": "bronze"|"silver", "estimate_code": "...", ...}. Bronze runs synchronously (200 with the result); silver enqueues a background run (202). estimate_code comes from the estimate route and is required: without one nothing runs (428), and with one that no longer matches nothing runs (409 with the new estimate). With no usable key Bronze does not check the code and calls no model: it answers 409 with the key reason, or records a failed result for a skill that fails the spec.
//	@Tags         skills
//	@Accept       json
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id  path  string  true  "skill id"
//	@Router       /v1/skills/{id}/evals/runs [post]
func (s *server) handleEvalRunSubmit(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "unreadable body"})
		return
	}
	var req struct {
		Tier string `json:"tier"`
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &req)
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	switch req.Tier {
	case "bronze":
		s.handleSkillBronze(w, r)
	case "silver":
		s.handleSilverRun(w, r)
	default:
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": `tier is required: "bronze" or "silver"`})
	}
}

// evalHarnessPrompt is the neutral persona the smoke run uses, so the grade
// reflects the SKILL, not whatever agent persona it happens to ride.
const evalHarnessPrompt = "You are a skill evaluation harness. Apply the skill you have been given to the user's request and respond as that skill directs."

// skillEvalRow is one skill_evals attempt written by a Bronze run.
type skillEvalRow struct {
	SkillID      string
	CollectiveID string
	Kind         string
	Status       string
	SkillLoaded  bool
	Prompt       string
	Output       string
	Detail       string
	TotalTokens  int
	KeySource    string
	RunBy        string
	// Vendor/Model are the resolved LLM that produced this run (ADR-0146 §4 —
	// every eval row, at every tier, records which model backed it).
	Vendor string
	Model  string
	// ContentHash is the skill's content hash (libs/skills.ContentHash) as of
	// this run — the grade staleness check compares it to the skill's current
	// hash to flag a passing badge that no longer reflects the skill as it
	// stands (ADR-0148 §1).
	ContentHash string
	// Payer is who pays for the run, as set when it started (ADR-0156 §4).
	Payer string
	// Token is the evals token the run was started with, if any.
	Token runToken
	// ID is the run's id, chosen before its model call so the usage record can
	// name it. Empty lets the database choose.
	ID string
}

// skillEvalStore persists eval attempts. A seam so the Bronze handler can be
// unit-tested without Postgres.
type skillEvalStore interface {
	InsertSkillEval(ctx context.Context, row skillEvalRow) (string, error)
}

// evalSkillLoader loads + decrypts one skill for the eval engine. A seam so the
// handlers can be unit-tested without Postgres.
type evalSkillLoader interface {
	// loadSkillForEval reads the working copy — what the editor is drafting.
	// For helpers that produce no evidence (suggest, improve, preflight).
	loadSkillForEval(ctx context.Context, skillID, collectiveID string) (evalSkillData, bool)
	// freezeSkillForEval freezes the working copy into an immutable version
	// (ADR-0186 §2) and returns that version, so a run's evidence names
	// content that cannot change under it. actorID is the caller.
	freezeSkillForEval(ctx context.Context, skillID, collectiveID, actorID string) (evalSkillData, bool)
	// loadSkillVersion reads one version; versionID "" is live.
	loadSkillVersion(ctx context.Context, skillID, collectiveID, versionID string) (evalSkillData, bool)
}

// evalSkillData is the decrypted skill a run needs.
type evalSkillData struct {
	ID          string
	Name        string
	Body        string
	WorkspaceID string
	RuntimeMode string
	Frontmatter json.RawMessage
	// Set when the content came from a version: its id, its content hash
	// (the identity evidence is stamped with) and its eval suite.
	VersionID   string
	ContentHash string
	Evals       json.RawMessage
}

// smokePrompt derives a generic exercise from the skill's description, so the run
// is representative without the author scripting one. Falls back to a neutral ask.
func smokePrompt(frontmatter json.RawMessage) string {
	var fm struct {
		Description string `json:"description"`
	}
	_ = json.Unmarshal(frontmatter, &fm)
	if d := strings.TrimSpace(fm.Description); d != "" {
		return "A user needs help with the following. Use your skill to respond.\n\n" + d
	}
	return "Demonstrate this skill on a representative task."
}

// BronzeResult is the JSON the Bronze endpoint returns + the shape the web panel
// renders ("here's what it did").
type BronzeResult struct {
	Status      string `json:"status"` // passed | failed | error
	SkillLoaded bool   `json:"skill_loaded"`
	Prompt      string `json:"prompt"`
	Output      string `json:"output"`
	Detail      string `json:"detail"`
	Model       string `json:"model"`
	Vendor      string `json:"vendor"`
	TotalTokens int    `json:"total_tokens"`
	KeySource   string `json:"key_source"`
	EvalID      string `json:"eval_id"`
	// Payer is "member" or "collective"; empty when no run started.
	Payer string `json:"payer,omitempty"`
}

// handleSkillBronze runs an on-demand Bronze smoke run for a skill (ADR-0156).
//
// POST /v1/skills/{id}/bronze
func (s *server) handleSkillBronze(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, BronzeResult{Status: "error", Detail: "no caller identity"})
		return
	}
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	skillID := r.PathValue("id")
	if _, err := uuid.Parse(skillID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, BronzeResult{Status: "error", Detail: "invalid skill id"})
		return
	}
	if _, ok := s.requireSkillAccess(w, r, skillID, collectiveID, skillWriteAccess); !ok {
		return
	}

	sk, ok := s.evalLoader.freezeSkillForEval(r.Context(), skillID, collectiveID, callerID)
	if !ok {
		httpx.RespondJSON(w, http.StatusNotFound, BronzeResult{Status: "error", Detail: "skill not found in this collective"})
		return
	}

	payer, err := s.evalPayer(r.Context(), collectiveID)
	if err != nil {
		s.logger.Error("eval settings read failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, BronzeResult{Status: "error", Detail: "could not check who pays for this run"})
		return
	}
	harness := silverHarness(callerID, "", "") // model-resolve as the triggering Partner
	resolved := s.resolveLLM(r.Context(), harness, collectiveID, evalKeyHolder(payer, callerID), "")
	var sent runStart
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&sent)
	}
	if !requireMaxCost(w, r, sent) {
		return
	}
	// With no usable key the code is not checked: the start is refused for the
	// key below, not as a changed estimate. A skill that fails the spec makes
	// no call, so it needs no key.
	noKey := s.evalKeyRefusal(resolved, payer)
	if noKey == "" && s.refuseStaleEstimate(w, r, sent, skillEstimateInput{
		tier: tierBronze, skill: sk, collectiveID: collectiveID,
		collectiveSlug: authctx.CollectiveSlug(r.Context()), payer: payer, resolved: resolved,
	}) {
		return
	}

	// Gate 1 — skillspec conformance (the "valid" half of Bronze, ADR-0081).
	var fm map[string]any
	_ = json.Unmarshal(sk.Frontmatter, &fm)
	res := skillspec.ValidateParts(sk.Name, fm, []byte(sk.Body), sk.Name)
	if !res.OK() {
		out := BronzeResult{Status: "failed", Detail: "Doesn't pass the skill spec yet: " + res.Summary(), Payer: payer}
		out.EvalID = s.recordEval(r.Context(), sk, collectiveID, callerID, out, smokePrompt(sk.Frontmatter))
		s.addRunCalls(r.Context(), out.EvalID, 0, 0)
		httpx.RespondJSON(w, http.StatusOK, out)
		return
	}

	// Gate 2 — one live smoke run on the neutral harness with ONLY this skill
	// injected (ADR-0137), exactly as a real run would compose it.
	prompt := smokePrompt(sk.Frontmatter)
	skillsContext := composeOneSovereignSkill(r.Context(), sk, authctx.CollectiveSlug(r.Context()), s.nativeCap)
	if noKey != "" {
		httpx.RespondJSON(w, http.StatusConflict, BronzeResult{Status: "error", Detail: noKey})
		return
	}
	payload, _ := json.Marshal(map[string]string{"query": prompt})
	body, status, llmResp := invokeAgent(r.Context(), s.llm, s.logger, harness, payload, resolved, skillsContext)

	out := BronzeResult{Prompt: prompt, SkillLoaded: skillsContext != "", Payer: payer}
	switch {
	case status != "ok" || llmResp == nil:
		out.Status = "error"
		out.Detail = "The smoke run couldn't complete — " + extractEvalError(body)
	case !out.SkillLoaded:
		// The skill resolved to a non-injected mode (e.g. Native, deferred) — it
		// can't be smoke-run on the Sovereign path yet.
		out.Status = "failed"
		out.Detail = "The skill didn't load into the run (its runtime mode isn't executable on-platform yet)."
	default:
		out.Status = "passed"
		out.Output = firstN(extractEvalText(body, "answer"), 1200)
		out.Model, out.Vendor = llmResp.Model, llmResp.Vendor
		out.TotalTokens = llmResp.Tokens.Total
		out.KeySource = llmResp.KeySource
	}

	// Meter the spend (ADR-0117) when the model actually ran.
	// The id is chosen here so the usage record can name the run.
	evalID := uuid.NewString()
	calls, failed := 0, 0
	if llmResp != nil {
		s.emitEvalRunUsage(r.Context(), collectiveID, callerID, payer, sk.ID, "bronze", evalID, llmResp)
		calls = 1
	}
	if status != "ok" {
		failed = 1
	}
	out.EvalID = evalID
	out.EvalID = s.recordEval(r.Context(), sk, collectiveID, callerID, out, prompt)
	s.addRunCalls(r.Context(), out.EvalID, calls, failed)
	httpx.RespondJSON(w, http.StatusOK, out)
}

// recordEval persists the attempt; best-effort (a storage miss still returns the
// run result to the Partner — the grade just won't stick).
func (s *server) recordEval(ctx context.Context, sk evalSkillData, collectiveID, callerID string, out BronzeResult, prompt string) string {
	if s.skillEvals == nil {
		return ""
	}
	// The frozen version's hash: exactly the content this run examined.
	hash := sk.ContentHash
	id, err := s.skillEvals.InsertSkillEval(ctx, skillEvalRow{
		ID: out.EvalID, SkillID: sk.ID, CollectiveID: collectiveID, Kind: "bronze",
		Status: out.Status, SkillLoaded: out.SkillLoaded, Prompt: prompt,
		Output: out.Output, Detail: out.Detail, TotalTokens: out.TotalTokens,
		KeySource: out.KeySource, RunBy: callerID,
		Vendor: out.Vendor, Model: out.Model, ContentHash: hash, Payer: out.Payer, Token: tokenOfRun(ctx),
	})
	if err != nil {
		s.logger.Error("eval: record skill_eval failed", "err", err, "skill", sk.Name)
		return ""
	}
	return id
}

// emitEvalLLMUsage writes one source=eval llm.usage event (ADR-0117) for a
// call that is not part of an eval run: it helps a member write a skill or
// grade an answer. The member who asks is its owner_partner, so the cost split
// bills them (ADR-0140, ADR-0158). It carries no payer, which belongs to runs
// (ADR-0156 §4), so the setting that has the collective pay for runs does not
// cover it.
// skillID/evalKind (ADR-0146 amends 0117/0118) let the Gold spend cap query
// per-skill, per-tier eval spend — omit (empty string) where the skill/kind
// isn't known or doesn't apply.
func (s *server) emitEvalLLMUsage(ctx context.Context, collectiveID, callerID, skillID, evalKind string, resp *LLMResponse) {
	s.writeEvalUsage(ctx, collectiveID, callerID, callerID, "", skillID, evalKind, "", resp)
}

// emitEvalRunUsage writes the record of one call of an eval run, and names the
// run, which is how the run's actual cost is read back. agent is left NULL.
// payer is who pays for the run (ADR-0156 §4): payerMember names the caller as
// owner_partner; payerCollective names no owner, and the cost split shares the
// record evenly. It is empty for a scheduled Gold run and a routing sweep. A
// scheduled Gold run is made as the enrolling member, who is billed for it
// (ADR-0146 §6), so it names them as owner too. A sweep names nobody, and the
// split shares it as collective overhead (ADR-0118 §3).
func (s *server) emitEvalRunUsage(ctx context.Context, collectiveID, callerID, payer, skillID, evalKind, runID string, resp *LLMResponse) {
	var ownerID string
	if payer == payerMember || (payer == "" && evalKind == "gold") {
		ownerID = callerID
	}
	s.writeEvalUsage(ctx, collectiveID, callerID, ownerID, payer, skillID, evalKind, runID, resp)
}

func (s *server) writeEvalUsage(ctx context.Context, collectiveID, callerID, ownerID, payer, skillID, evalKind, runID string, resp *LLMResponse) {
	id := uuid.New().String()
	payload := map[string]any{
		"outbox_id":          id,
		"collective_id":      collectiveID,
		"source":             "eval",
		"vendor":             resp.Vendor,
		"model":              resp.Model,
		"key_source":         resp.KeySource,
		"input_tokens":       resp.Tokens.Input,
		"cache_write_tokens": resp.Tokens.CacheWrite,
		"cache_read_tokens":  resp.Tokens.CacheRead,
		"output_tokens":      resp.Tokens.Output,
		"caller_partner":     callerID,
		"owner_partner":      ownerID,
		"payer":              payer,
		"occurred_at":        time.Now().UTC().Format(time.RFC3339Nano),
		"skill_id":           skillID,
		"eval_kind":          evalKind,
		"eval_run_id":        runID,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	if err := s.outbox.InsertOutbox(ctx, id, collectiveID, "llm.usage", b); err != nil {
		s.logger.Error("eval llm.usage emit failed", "err", err)
	}
}

// firstN cuts s to at most n bytes, on a character boundary, and marks the cut:
// Postgres refuses text that is not valid UTF-8.
func firstN(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

// extractEvalText pulls the response field out of invokeAgent's JSON body.
func extractEvalText(body json.RawMessage, field string) string {
	var m map[string]any
	if json.Unmarshal(body, &m) != nil {
		return ""
	}
	if v, ok := m[field].(string); ok {
		return v
	}
	return ""
}

// extractEvalError pulls a human error out of invokeAgent's error body.
func extractEvalError(body json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(body, &m) == nil {
		if e, ok := m["error"].(string); ok && e != "" {
			return e
		}
	}
	return "the model returned no usable result"
}
