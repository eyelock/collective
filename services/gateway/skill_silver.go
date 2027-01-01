// Silver grade — the on-demand eval loop (ADR-0140, S3) + trigger eval
// (ADR-0142, S4). Where Bronze is one smoke run, Silver is the full
// agentskills.io eval suite: each case runs twice (with the skill injected, and
// a no-skill baseline), deterministic `checks` grade in Go and subjective
// `assertions` grade via one LLM-judge call, and the skill earns Silver when its
// with-skill pass rate clears the configured threshold AND beats its baseline AND
// its description reliably triggers selection among synthetic decoys (S4 gate).
//
// This file owns the eval FORMAT, the pure grading/validation/judge logic, and
// the HTTP handlers — all behind the store + LLM seams so the orchestration is
// unit-testable without Postgres or a live model. The River worker that drives a
// run lives in skill_silver_worker.go; the trigger pure functions live in
// skill_trigger.go; the SQL lives in skill_eval_store.go.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// ---------------------------------------------------------------------------
// Fixture types, grading primitives, and the run-lifecycle vocabulary are
// canonically defined in internal/evals (ADR-0178 Part 2 Slice A) — subject-
// agnostic, shared with every eval tier (and, per ADR-0170, agent evals).
// These are type aliases (identical underlying type, zero behavior change),
// kept so the rest of this package's Silver-specific code reads unchanged.
// ---------------------------------------------------------------------------

type evalCase = evals.EvalCase
type caseResults = evals.CaseResults
type legSummary = evals.LegSummary
type benchmark = evals.Benchmark
type evalCaseRow = evals.CaseRow

// benchmarkDoc is the {"run_summary": …} envelope (agentskills.io shape).
// Trigger is populated by the S4 trigger leg and stored in the same JSONB column.
// Stays in this package: the trigger leg (ADR-0142 S4) is Silver-specific, not
// part of the shared eval-engine primitives.
type benchmarkDoc struct {
	RunSummary benchmark       `json:"run_summary"`
	Trigger    *triggerSummary `json:"trigger,omitempty"`
}

// ---------------------------------------------------------------------------
// Store + job seams — faked in unit tests.
// ---------------------------------------------------------------------------

// silverRunRow is the queued skill_evals row a Silver (or Gold, ADR-0146)
// submission inserts.
type silverRunRow struct {
	SkillID          string
	CollectiveID     string
	RunBy            string
	AppliedThreshold float64
	// Kind defaults to "silver" when empty (Gold's GoldEvalWorker passes "gold").
	Kind string
	// Payer is who pays, as set when a member started the run (ADR-0156 §4).
	// Empty for scheduled Gold runs and routing sweeps.
	Payer string
	// Token is the evals token the run was started with, if any.
	Token runToken
}

// runListItem is one row of the eval-history list.
type runListItem struct {
	runToken
	RunID            string          `json:"run_id"`
	Kind             string          `json:"kind"`
	Status           string          `json:"status"`
	CreatedAt        string          `json:"created_at"`
	AppliedThreshold float64         `json:"applied_threshold"`
	Benchmark        json.RawMessage `json:"benchmark,omitempty"`
	// Vendor/Model (ADR-0146 §4) — which model produced this run, so the
	// history table can tell apart runs of the same kind against different
	// models (Gold's whole point once a skill watches more than one).
	Vendor string `json:"vendor,omitempty"`
	Model  string `json:"model,omitempty"`
	// Payer is "member" or "collective" (ADR-0156 §4); empty when the setting
	// did not apply to the run.
	Payer string `json:"payer,omitempty"`
	// Cost is what a finished run actually cost.
	Cost *evalRunCost `json:"cost,omitempty"`
}

// runDetail is one polled run; cases are present only at a terminal status.
type runDetail struct {
	runToken
	RunID            string          `json:"run_id"`
	Kind             string          `json:"kind"`
	Status           string          `json:"status"`
	CreatedAt        string          `json:"created_at"`
	AppliedThreshold float64         `json:"applied_threshold"`
	Benchmark        json.RawMessage `json:"benchmark,omitempty"`
	Cases            []caseDetail    `json:"cases,omitempty"`
	Vendor           string          `json:"vendor,omitempty"`
	Model            string          `json:"model,omitempty"`
	Payer            string          `json:"payer,omitempty"`
	// Reason says why a Bronze run did not pass; it has no cases to say it.
	Reason string `json:"reason,omitempty"`
	// Cost is what a finished run actually cost.
	Cost *evalRunCost `json:"cost,omitempty"`
}

// caseDetail is one case in a polled terminal run.
type caseDetail struct {
	CaseID        int         `json:"case_id"`
	Prompt        string      `json:"prompt"`
	WithOutput    string      `json:"with_output"`
	WithoutOutput string      `json:"without_output"`
	Results       caseResults `json:"results"`
	WithPasses    int         `json:"with_passes"`
	WithoutPasses int         `json:"without_passes"`
	Total         int         `json:"total"`
	Skipped       bool        `json:"skipped"`
	// Reason says why the case failed with the skill; empty for one that passed.
	Reason string `json:"reason,omitempty"`
}

// silverStore is the persistence seam for the Silver run lifecycle + history.
// SQL impl in skill_eval_store.go is E2E-covered (ADR-0036), excluded from unit
// diff-coverage; the orchestration above it is faked in tests.
type silverStore interface {
	GetEvalsJSON(ctx context.Context, skillID, collectiveID string) (json.RawMessage, bool, error)
	SaveEvalsJSON(ctx context.Context, skillID, collectiveID string, raw json.RawMessage) (bool, error)
	InsertSilverRun(ctx context.Context, row silverRunRow) (string, error)
	UpdateRunStatus(ctx context.Context, runID, status string) error
	// CompleteRun stamps the resolved vendor/model (ADR-0146 §4) and the
	// skill's content hash as of this run (ADR-0148 §1) alongside the
	// terminal status + benchmark — neither is known until the run executes.
	// modelPinned records whether this run pinned an explicit target_vendor/
	// target_model (ADR-0146 §3) rather than riding the default resolution
	// chain — only a non-pinned row can go stale when the collective's
	// default model changes (ADR-0148 §2).
	CompleteRun(ctx context.Context, runID, status, vendor, model, contentHash string, modelPinned bool, bench json.RawMessage) error
	InsertEvalCase(ctx context.Context, runID string, c evalCaseRow) error
	ListRuns(ctx context.Context, skillID, collectiveID string) ([]runListItem, error)
	GetRun(ctx context.Context, skillID, runID, collectiveID string) (runDetail, bool, error)
	GetRunCases(ctx context.Context, runID string) ([]caseDetail, error)
	CollectiveEvalSettings(ctx context.Context, collectiveID string) (threshold float64, minCases int, found bool, err error)
	PartnerEvalSettings(ctx context.Context, partnerID string) (threshold float64, found bool, err error)
	// LoadSiblingDescriptions returns up to 5 non-empty descriptions from other
	// skills in the same workspace — used as decoys by the S4 trigger leg.
	LoadSiblingDescriptions(ctx context.Context, skillID, workspaceID string) ([]string, error)
}

// SilverEvalArgs is the River job payload. Everything the background worker needs
// is carried here — there is no request context once the job runs.
type SilverEvalArgs struct {
	RunID            string  `json:"run_id"`
	SkillID          string  `json:"skill_id"`
	CollectiveID     string  `json:"collective_id"`
	CollectiveSlug   string  `json:"collective_slug"`
	CallerID         string  `json:"caller_id"`
	AppliedThreshold float64 `json:"applied_threshold"`
	// RunKind defaults to "silver" when empty; Gold's GoldEvalWorker sets
	// "gold" (ADR-0146 §7 — Gold reuses this exact run engine on a different
	// trigger). Named RunKind, not Kind, because River's job-type
	// discriminator already owns the Kind() method name on this type.
	RunKind string `json:"run_kind,omitempty"`
	// VersionID is the version a Silver run examines, frozen from the working
	// copy at submit (ADR-0186 §2). Gold leaves it empty and runs live.
	VersionID string `json:"version_id,omitempty"`
	// TargetVendor/TargetModel optionally pin the eval harness to a specific
	// model (ADR-0146 §3) instead of inheriting the ADR-0119 default chain.
	// Silver: an optional per-run override. Gold: always set, from the
	// enrolled target being run.
	TargetVendor string `json:"target_vendor,omitempty"`
	TargetModel  string `json:"target_model,omitempty"`
	// GoldTargetID/GoldContentHash are set only when RunKind == "gold": the
	// enrolled target row to update on completion, and the content hash the
	// sweep observed when it decided this target needed a real run (ADR-0146
	// §2 — captured at decision time, not re-read at completion, so an edit
	// mid-run can't silently mask itself).
	GoldTargetID    string `json:"gold_target_id,omitempty"`
	GoldContentHash string `json:"gold_content_hash,omitempty"`
	// RoutingCandidateID is set only when RunKind == "routing" (ADR-0159
	// §3-§5, issue #503): the skill_routing_candidates row this pinned run
	// is sweeping evidence for. runSilver's completion hook
	// (finishRoutingSweepRun, skill_routing_candidates_worker.go) re-derives
	// the skill's routable bar against it once every sweep run is terminal.
	RoutingCandidateID string `json:"routing_candidate_id,omitempty"`
	// EnrolledBy is the member a Gold run's alerts go to (ADR-0146 §8). Set
	// only when RunKind == "gold"; CallerID is the member the run is made as.
	EnrolledBy string `json:"enrolled_by,omitempty"`
	// Payer is who pays for a run a member started (ADR-0156 §4), as set at
	// submit, so a later change of the setting does not reach it.
	Payer string `json:"payer,omitempty"`
	// calls counts the model calls of the attempt being run; never queued.
	calls *int
}

// Kind is River's job-type discriminator.
func (SilverEvalArgs) Kind() string { return "silver_eval" }

// evalJobEnqueuer is the River seam: the submit handler enqueues; tests fake it.
type evalJobEnqueuer interface {
	enqueueSilver(ctx context.Context, args SilverEvalArgs) error
}

// ---------------------------------------------------------------------------
// Defaults.
// ---------------------------------------------------------------------------

// defaultSilverThreshold is the platform floor when a collective has set none.
const defaultSilverThreshold = 0.60

// silverPassThreshold resolves the rubric for a run (ADR-0140 §7): the collective
// floor (default 60%), raised — never lowered — by the Partner's personal bar.
// Also returns the collective floor and the collective minimum case count.
func silverPassThreshold(collT float64, collFound bool, partT float64, partFound bool) (applied, floor float64) {
	floor = defaultSilverThreshold
	if collFound {
		floor = collT
	}
	applied = floor
	if partFound && partT > applied {
		applied = partT
	}
	return applied, floor
}

// silverGrade applies the rubric (ADR-0140 §7 + ADR-0142 S4): the with-skill
// pass rate must clear the threshold AND not regress against the baseline AND
// (when trig is non-nil) the trigger score must have passed.
func silverGrade(b benchmark, threshold float64, trig *triggerSummary) string {
	if b.WithSkill.PassRate+1e-9 < threshold || b.WithSkill.PassRate+1e-9 < b.WithoutSkill.PassRate {
		return evals.StatusFailed
	}
	if trig != nil && !trig.Passed {
		return evals.StatusFailed
	}
	return evals.StatusPassed
}

// ---------------------------------------------------------------------------
// HTTP handlers.
// ---------------------------------------------------------------------------

// handleGetEvals returns the skill's authored evals_json plus the resolved Silver
// rubric (so the editor renders the threshold copy in one fetch).
//
// GET /v1/skills/{id}/evals
func (s *server) handleGetEvals(w http.ResponseWriter, r *http.Request) {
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
	if _, ok := s.requireSkillAccess(w, r, skillID, collectiveID, skillReadAccess); !ok {
		return
	}
	raw, ok, err := s.silver.GetEvalsJSON(r.Context(), skillID, collectiveID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not load evals"})
		return
	}
	if !ok {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"error": "skill not found in this collective"})
		return
	}
	if len(raw) == 0 {
		raw = json.RawMessage(`null`)
	}
	applied, floor, minCases := s.resolveThreshold(r.Context(), collectiveID, callerID)
	httpx.RespondJSON(w, http.StatusOK, map[string]any{
		"evals":     raw,
		"threshold": applied,
		"floor":     floor,
		"min_cases": minCases,
	})
}

// handlePutEvals validates + saves the skill's evals_json.
//
// PUT /v1/skills/{id}/evals
func (s *server) handlePutEvals(w http.ResponseWriter, r *http.Request) {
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
	var body struct {
		Evals json.RawMessage `json:"evals"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Evals) == 0 {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "request body needs an 'evals' document"})
		return
	}
	doc, cerrs, err := evals.ValidateEvals(body.Evals)
	if err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if len(cerrs) > 0 {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]any{"error": "some cases are invalid", "case_errors": cerrs})
		return
	}
	// Re-marshal the validated doc so what we store is canonical.
	canonical, _ := json.Marshal(doc)
	ok, err := s.silver.SaveEvalsJSON(r.Context(), skillID, collectiveID, canonical)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not save evals"})
		return
	}
	if !ok {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"error": "skill not found in this collective"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]any{"status": "saved", "case_count": len(doc.Evals)})
}

// handleSuggestEvals drafts 3–5 eval cases from the skill body (ADR-0140 §4).
// Metered (Partner-billed). The web wizard pre-populates from this; nothing is
// saved until the Partner PUTs.
//
// POST /v1/skills/{id}/evals/suggest
func (s *server) handleSuggestEvals(w http.ResponseWriter, r *http.Request) {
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
	prompt := suggestEvalsPrompt(sk)
	harness := registryAgent{
		Name:          "skill-eval-suggester",
		OwnerPartner:  callerID,
		SystemPrompt:  "You design evaluation cases for AI skills. Reply only with the requested JSON.",
		ResponseField: "answer",
	}
	resolved := s.resolveLLM(r.Context(), harness, collectiveID, callerID, "")
	payload, _ := json.Marshal(map[string]string{"query": prompt})
	respBody, status, llmResp := invokeAgent(r.Context(), s.llm, s.logger, harness, payload, resolved, "")
	if llmResp != nil {
		s.emitEvalLLMUsage(r.Context(), collectiveID, callerID, skillID, "silver", llmResp)
	}
	if status != "ok" {
		httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"error": "could not draft cases — " + extractEvalError(respBody)})
		return
	}
	cases := parseSuggestedCases(extractEvalText(respBody, "answer"))
	httpx.RespondJSON(w, http.StatusOK, map[string]any{"cases": cases})
}

// suggestEvalsPrompt asks for 3–5 canonical cases (plain assertions, no checks —
// those need human intent to be meaningful, ADR-0140 §4).
func suggestEvalsPrompt(sk evalSkillData) string {
	var fm struct {
		Description string `json:"description"`
	}
	_ = json.Unmarshal(sk.Frontmatter, &fm)
	return fmt.Sprintf(`Draft 3 to 5 realistic evaluation cases for this skill.

Skill name: %s
Skill description: %s

Skill body:
%s

Reply with ONLY this JSON, no prose:
{"cases":[{"id":1,"prompt":"a realistic user message","expected_output":"what a good answer looks like","assertions":["a checkable claim about the answer"]}]}`,
		sk.Name, fm.Description, firstN(sk.Body, 4000))
}

// parseSuggestedCases pulls the {"cases":[…]} array out of the model reply.
func parseSuggestedCases(reply string) []evalCase {
	start := strings.Index(reply, "{")
	end := strings.LastIndex(reply, "}")
	if start < 0 || end < start {
		return []evalCase{}
	}
	var parsed struct {
		Cases []evalCase `json:"cases"`
	}
	if err := json.Unmarshal([]byte(reply[start:end+1]), &parsed); err != nil || len(parsed.Cases) == 0 {
		return []evalCase{}
	}
	// Stable ids if the model omitted/duplicated them.
	for i := range parsed.Cases {
		if parsed.Cases[i].ID == 0 {
			parsed.Cases[i].ID = i + 1
		}
	}
	return parsed.Cases
}

// handleSilverRun submits a Silver run as a background job (ADR-0140 §6).
//
// POST /v1/skills/{id}/evals/runs with {"tier":"silver"} (dispatched by handleEvalRunSubmit)
func (s *server) handleSilverRun(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "no caller identity"})
		return
	}
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	collectiveSlug := authctx.CollectiveSlug(r.Context())
	skillID := r.PathValue("id")
	if _, err := uuid.Parse(skillID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid skill id"})
		return
	}
	if _, ok := s.requireSkillAccess(w, r, skillID, collectiveID, skillWriteAccess); !ok {
		return
	}

	// Optional single-model override (ADR-0146 §3, amends this endpoint): a
	// Partner may pin this one run to a specific model instead of inheriting
	// the default resolution chain. Absent body / empty fields → unchanged
	// behaviour. A body-read failure is not fatal — proceed without a pin.
	var pin struct {
		TargetVendor string `json:"target_vendor"`
		TargetModel  string `json:"target_model"`
		runStart
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&pin)
	}
	if !requireMaxCost(w, r, pin.runStart) {
		return
	}

	raw, ok, err := s.silver.GetEvalsJSON(r.Context(), skillID, collectiveID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not load evals"})
		return
	}
	if !ok {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"error": "skill not found in this collective"})
		return
	}
	if len(raw) == 0 {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "this skill has no evals yet — author some before running Silver"})
		return
	}
	doc, cerrs, verr := evals.ValidateEvals(raw)
	if verr != nil || len(cerrs) > 0 {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]any{"error": "stored evals are invalid — re-save them", "case_errors": cerrs})
		return
	}
	runnable, _ := evals.RunnableCases(doc)
	if len(runnable) == 0 {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "no runnable cases (cases with input files are not supported yet)"})
		return
	}

	applied, _, minCases := s.resolveThreshold(r.Context(), collectiveID, callerID)
	if minCases > 0 && len(doc.Evals) < minCases {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("this collective requires at least %d eval cases for Silver", minCases)})
		return
	}

	// Free preflight: run skillspec.Advise against the stored description. On any
	// hints, return them as a structured 400 so the web tier can render a warning
	// fragment; ?bypass=1 skips this gate.
	if r.URL.Query().Get("bypass") != "1" {
		if sk, ok := s.evalLoader.loadSkillForEval(r.Context(), skillID, collectiveID); ok {
			if hints := descriptionPreflight(sk); len(hints) > 0 {
				httpx.RespondJSON(w, http.StatusBadRequest, map[string]any{"preflight_hints": hints})
				return
			}
		}
	}

	// Who pays is decided now and travels with the run (ADR-0156 §4). Without
	// a key for that payer the run does not start.
	payer, err := s.evalPayer(r.Context(), collectiveID)
	if err != nil {
		s.logger.Error("eval settings read failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not check who pays for this run"})
		return
	}
	harness := silverHarness(callerID, pin.TargetVendor, pin.TargetModel)
	resolved := s.resolveLLM(r.Context(), harness, collectiveID, evalKeyHolder(payer, callerID), "")
	if why := s.evalKeyRefusal(resolved, payer); why != "" {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"error": why})
		return
	}
	sk, ok := s.evalLoader.loadSkillForEval(r.Context(), skillID, collectiveID)
	if !ok {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not load the skill"})
		return
	}
	if s.refuseStaleEstimate(w, r, pin.runStart, skillEstimateInput{
		tier: tierSilver, skill: sk, collectiveID: collectiveID, collectiveSlug: collectiveSlug,
		doc: doc, payer: payer, resolved: resolved,
	}) {
		return
	}

	// Freeze what this run will examine, so an edit while it is queued or
	// running cannot change it (ADR-0186 §2).
	frozen, ok := s.evalLoader.freezeSkillForEval(r.Context(), skillID, collectiveID, callerID)
	if !ok {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not snapshot the skill"})
		return
	}

	runID, err := s.silver.InsertSilverRun(r.Context(), silverRunRow{
		SkillID: skillID, CollectiveID: collectiveID, RunBy: callerID, AppliedThreshold: applied,
		Payer: payer, Token: tokenOfRun(r.Context()),
	})
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not start run"})
		return
	}
	if err := s.evalJobs.enqueueSilver(r.Context(), SilverEvalArgs{
		RunID: runID, SkillID: skillID, CollectiveID: collectiveID,
		CollectiveSlug: collectiveSlug, CallerID: callerID, AppliedThreshold: applied,
		TargetVendor: pin.TargetVendor, TargetModel: pin.TargetModel,
		VersionID: frozen.VersionID, Payer: payer,
	}); err != nil {
		// The row exists but the job didn't enqueue — mark it errored so the UI
		// surfaces a failure rather than a run that never moves.
		_ = s.silver.CompleteRun(r.Context(), runID, "error", "", "", "", false, json.RawMessage(`{}`))
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not queue run"})
		return
	}
	httpx.RespondJSON(w, http.StatusAccepted, map[string]string{"run_id": runID, "status": "queued"})
}

// resolveThreshold resolves the applied threshold, collective floor, and minimum
// case count for a run (ADR-0140 §7).
func (s *server) resolveThreshold(ctx context.Context, collectiveID, partnerID string) (applied, floor float64, minCases int) {
	collT, minCases, collFound, err := s.silver.CollectiveEvalSettings(ctx, collectiveID)
	if err != nil {
		s.logger.Warn("eval: collective settings lookup failed", "err", err)
	}
	partT, partFound, err := s.silver.PartnerEvalSettings(ctx, partnerID)
	if err != nil {
		s.logger.Warn("eval: partner settings lookup failed", "err", err)
	}
	applied, floor = silverPassThreshold(collT, collFound, partT, partFound)
	return applied, floor, minCases
}

// handleListRuns lists a skill's eval runs, newest first (ADR-0140 §9).
//
// GET /v1/skills/{id}/evals/runs
func (s *server) handleListRuns(w http.ResponseWriter, r *http.Request) {
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	skillID := r.PathValue("id")
	if _, err := uuid.Parse(skillID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid skill id"})
		return
	}
	if _, ok := s.requireSkillAccess(w, r, skillID, collectiveID, skillReadAccess); !ok {
		return
	}
	runs, err := s.silver.ListRuns(r.Context(), skillID, collectiveID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not list runs"})
		return
	}
	if runs == nil {
		runs = []runListItem{}
	}
	ids := make([]string, len(runs))
	for i := range runs {
		ids[i] = runs[i].RunID
	}
	costs := s.runCosts(r.Context(), collectiveID, ids)
	for i := range runs {
		if c, ok := costs[runs[i].RunID]; ok && evals.IsTerminal(runs[i].Status) {
			runs[i].Cost = &c
		}
	}
	httpx.RespondJSON(w, http.StatusOK, runs)
}

// handleGetRun polls one run; includes cases once terminal (ADR-0140 §6).
//
// GET /v1/skills/{id}/evals/runs/{run_id}
func (s *server) handleGetRun(w http.ResponseWriter, r *http.Request) {
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	skillID := r.PathValue("id")
	if _, ok := s.requireSkillAccess(w, r, skillID, collectiveID, skillReadAccess); !ok {
		return
	}
	runID := r.PathValue("run_id")
	if _, err := uuid.Parse(runID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid run id"})
		return
	}
	run, ok, err := s.silver.GetRun(r.Context(), skillID, runID, collectiveID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not load run"})
		return
	}
	if !ok {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"error": "run not found"})
		return
	}
	if evals.IsTerminal(run.Status) {
		cases, err := s.silver.GetRunCases(r.Context(), runID)
		if err == nil {
			sort.Slice(cases, func(i, j int) bool { return cases[i].CaseID < cases[j].CaseID })
			for i := range cases {
				c := &cases[i]
				c.Reason = failedCaseReason(c.Skipped, c.Results.DispatchError, c.WithPasses, c.Total, c.Results.CheckResults, c.Results.AssertionResults)
			}
			run.Cases = cases
		}
		if c, ok := s.runCosts(r.Context(), collectiveID, []string{runID})[runID]; ok {
			run.Cost = &c
		}
	}
	httpx.RespondJSON(w, http.StatusOK, run)
}
