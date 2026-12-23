// skill_routing_candidates.go — ADR-0159 slice 2 (§3-§5, issue #503): the
// data-driven hot-skill trigger, the cost-bearer knob, sweep orchestration
// (riding R1's Silver engine, skill_silver.go/skill_silver_worker.go), and
// the suggestion + consent flow that flips skills.routing_fidelity.
//
// Policy settled on the #443 thread: the trigger EMITS A CANDIDATE, never a
// run. A queued candidate becomes a 'suggested' sweep quote; ONLY an explicit
// human accept (recorded who + when, gated by the collective's
// routing_sweep_bearer notch) enqueues real Silver spend. When a sweep
// clears the skill's own routable bar (R1's deriveRoutingTargets), the
// candidate becomes 'proven' and a SEPARATE suggestion — flipping the dial
// itself — again requires an explicit accept. There is no unattended path
// from detection to spend, and none from proof to a routed dispatch.
//
// This file owns the pure trigger math + state-machine transitions + HTTP
// handlers; the periodic detection/staleness job lives in
// skill_routing_candidates_worker.go; the SQL lives in
// skill_routing_candidates_store.go.
package main

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// ---------------------------------------------------------------------------
// Constants.
// ---------------------------------------------------------------------------

// routingCandidateWindow is the trailing volume/cost window (ADR-0159 §3).
const routingCandidateWindow = 30 * 24 * time.Hour

// maxCandidateModels caps how many cheaper models a sweep proves per
// candidate — proving cost scales with this, so it stays small.
const maxCandidateModels = 3

// defaultPerCaseCostEstimate is the platform-default $/case sweep-cost
// estimate used only when a skill has no eval history at all yet (evals
// authored but never run — plausible for a freshly hot skill). Deliberately
// conservative-high (three legs — with-skill, baseline, judge — at a
// mid-tier per-call cost) so a never-run skill is never UNDER-estimated into
// tripping the trigger too easily. Skills with real eval history use their
// own measured average instead (perCaseCostEstimate below).
const defaultPerCaseCostEstimate = 0.03

// callsPerCaseApprox approximates how many metered LLM calls one eval case
// costs (with-skill leg + baseline leg + judge call, skill_silver_worker.go's
// runSilver) — used to turn a per-CALL average (what llm_usage actually
// tracks) into a per-CASE sweep-cost estimate.
const callsPerCaseApprox = 3.0

// routingSweepCapDefaultCents is the per-candidate spend cap floor (ratified
// 2026-07-06): $5, patterned on Gold's monthly cap (skill_gold_store.go).
const routingSweepCapDefaultCents = 500

// routingDismissCoolOff is how long a dismissed candidate stays quiet before
// the detection job reconsiders it (§4's "don't re-nag").
const routingDismissCoolOff = 14 * 24 * time.Hour

// ---------------------------------------------------------------------------
// Pure trigger math (ADR-0159 §3) — unit-tested without Postgres.
// ---------------------------------------------------------------------------

// ratedModel is one catalogue (vendor, model) with its blended $/MTok rate
// (input + output — the same ordering key R1's deriveRoutingTargets uses).
type ratedModel struct {
	Vendor string
	Model  string
	Rate   float64
}

// cheapestCandidates returns up to max enabled, priced catalogue models that
// are STRICTLY cheaper than currentRate, excluding the (vendor, model)
// actually serving today, cheapest-first. An empty currentRate (nothing
// served yet) or an already-cheapest current model yields no candidates —
// there is nothing to prove against.
func cheapestCandidates(catalogue []ratedModel, curVendor, curModel string, currentRate float64, max int) []ratedModel {
	if currentRate <= 0 {
		return nil
	}
	var pool []ratedModel
	for _, m := range catalogue {
		if m.Vendor == curVendor && m.Model == curModel {
			continue
		}
		if m.Rate > 0 && m.Rate < currentRate {
			pool = append(pool, m)
		}
	}
	sort.Slice(pool, func(i, j int) bool { return pool[i].Rate < pool[j].Rate })
	if len(pool) > max {
		pool = pool[:max]
	}
	return pool
}

// priceRatio is the cheapest candidate's rate as a fraction of the rate
// actually serving today — the ADR's cheapest_candidate_price_ratio.
func priceRatio(cheapestRate, currentRate float64) float64 {
	if currentRate <= 0 {
		return 1
	}
	return cheapestRate / currentRate
}

// projectedMonthlySaving is ADR-0159 §3's headline number: the window's
// actual spend times the fraction a switch to the cheapest proven model
// would shave off. A projection over the SAME window used for volume (30d
// stands in for "monthly" — documented approximation, not a calendar month).
func projectedMonthlySaving(windowCost, ratio float64) float64 {
	saving := windowCost * (1 - ratio)
	if saving < 0 {
		return 0
	}
	return saving
}

// perCaseCostEstimate derives a $/case sweep-cost estimate from the skill's
// own eval history (source='eval' llm_usage rows) when it has any, else
// falls back to the platform default. callCount/avgCost come from a plain
// COUNT/AVG over the skill's eval-source ledger rows — an approximation
// (average cost per METERED CALL, not per case) scaled by
// callsPerCaseApprox to estimate per-CASE cost; documented, not exact.
func perCaseCostEstimate(callCount int64, avgCost float64) float64 {
	if callCount == 0 {
		return defaultPerCaseCostEstimate
	}
	return avgCost * callsPerCaseApprox
}

// sweepCostEstimate is the ADR §3 gate's denominator: proving nCases cases
// against nCandidateModels models, each case costing perCase.
func sweepCostEstimate(nCases, nCandidateModels int, perCase float64) float64 {
	if nCases <= 0 || nCandidateModels <= 0 {
		return 0
	}
	return float64(nCases*nCandidateModels) * perCase
}

// isRoutingCandidate is the trigger itself (ADR-0159 §3): a skill becomes a
// candidate only when it HAS an eval suite (nCases > 0 — a skill with no
// evals is permanently Static, by design, ADR Consequences), there is at
// least one cheaper proven-catalogue candidate to sweep against, and the
// projected saving clears the estimated sweep cost. A cold skill (near-zero
// window cost) never trips this regardless of sweepCost, because
// projectedSaving collapses toward zero with it — YAGN is structural here,
// not a special case.
func isRoutingCandidate(nCases, nCandidateModels int, projectedSaving, sweepCost float64) bool {
	if nCases <= 0 || nCandidateModels <= 0 {
		return false
	}
	return projectedSaving > sweepCost
}

// ---------------------------------------------------------------------------
// Types + store seam.
// ---------------------------------------------------------------------------

// routingCandidateModel is one entry of the candidate_models JSONB column.
type routingCandidateModel struct {
	Vendor string  `json:"vendor"`
	Model  string  `json:"model"`
	Rate   float64 `json:"blended_rate_per_mtok"`
}

// routingCandidateRow mirrors one skill_routing_candidates row.
type routingCandidateRow struct {
	ID                     string
	SkillID                string
	CollectiveID           string
	WindowCalls            int64
	WindowCost             float64
	CurrentVendor          string
	CurrentModel           string
	CheapestVendor         string
	CheapestModel          string
	CheapestPriceRatio     float64
	ProjectedMonthlySaving float64
	SweepCostEst           float64
	CandidateModels        []routingCandidateModel
	Status                 string
	SweepRunsTotal         int
	SweepRunsDone          int
	ProvenEvalID           string
	ProvenVendor           string
	ProvenModel            string
	DismissedUntil         *time.Time
	AcceptedBy             string
	AcceptedAt             *time.Time
}

// routingSkillRef is one (skill, collective) pair in the detection universe
// (has an authored eval suite, enabled on at least one agent).
type routingSkillRef struct {
	SkillID      string
	CollectiveID string
	NCases       int
}

// routingCandidateStore is the persistence seam (ADR-0030): raw queries here,
// the trigger math + state transitions above/around it are unit-tested with
// a fake. SQL impl in skill_routing_candidates_store.go, E2E-covered.
type routingCandidateStore interface {
	// CandidateUniverse lists every (skill, collective) with an authored eval
	// suite that's enabled on at least one agent — the detection job's
	// worklist. Skills with no evals never appear (permanently Static).
	CandidateUniverse(ctx context.Context) ([]routingSkillRef, error)
	// WindowStats sums this skill's serving volume/cost over the trailing
	// window: every source='gateway' llm_usage row for an agent that carries
	// this skill enabled (agent_skills join). Approximation, documented at
	// the call site: a multi-skill agent's whole dispatch cost is attributed
	// to EACH of its enabled skills, so a shared agent over-counts every
	// skill it carries.
	WindowStats(ctx context.Context, skillID, collectiveID string, since time.Time) (calls int64, cost float64, err error)
	// CurrentServingModel returns the (vendor, model) with the HIGHEST
	// blended rate actually used to serve this skill's agents in the window
	// — the conservative stand-in for "the model this skill runs today"
	// (skills don't carry their own pin; the agent's resolved dispatch does,
	// and an agent may resolve to different models over time/tiers). found
	//=false when nothing served in the window (a genuinely cold skill).
	CurrentServingModel(ctx context.Context, skillID, collectiveID string, since time.Time) (vendor, model string, rate float64, found bool, err error)
	// EvalCostHistory sums the skill's own source='eval' llm_usage rows —
	// perCaseCostEstimate's input.
	EvalCostHistory(ctx context.Context, skillID, collectiveID string) (callCount int64, avgCost float64, err error)
	// GetCandidate loads the live row for (skill, collective), if any.
	GetCandidate(ctx context.Context, skillID, collectiveID string) (routingCandidateRow, bool, error)
	// UpsertCandidate inserts or refreshes the live row's computed stats
	// (window/pricing/candidate-model fields), leaving status untouched on an
	// update — the detection job's separate transition calls own status.
	// Returns the row id.
	UpsertCandidate(ctx context.Context, row routingCandidateRow) (string, error)
	// SetStatus transitions status (+ optionally dismissed_until). Bare
	// status write — callers apply the state-machine rule.
	SetStatus(ctx context.Context, candidateID, status string, dismissedUntil *time.Time) error
	// StartSweep records sweep_started_at=now + sweep_runs_total, moving
	// status to 'sweeping'.
	StartSweep(ctx context.Context, candidateID string, runsTotal int) error
	// RecordSweepRunDone increments sweep_runs_done by one and returns the
	// (done, total) pair so the caller can tell when the sweep is complete.
	RecordSweepRunDone(ctx context.Context, candidateID string) (done, total int, err error)
	// MarkProven sets status='proven' + the proving (eval_id, vendor, model).
	MarkProven(ctx context.Context, candidateID, evalID, vendor, model string) error
	// SweepSpentCents sums this skill's source='eval' spend since the
	// candidate's sweep_started_at (ADR-0146 §6 cap pattern, per-candidate
	// rather than per-target).
	SweepSpentCents(ctx context.Context, skillID string, since time.Time) (int, error)
	// RoutingSweepSettings reads the collective's §5 knob + per-candidate
	// cap; found=false (no collective_eval_settings row) means platform
	// defaults ('platform' bearer, $5 cap).
	RoutingSweepSettings(ctx context.Context, collectiveID string) (bearer string, capCents int, found bool, err error)
	// AcceptSweep records who authorized the sweep spend — the routing
	// analogue of Gold enrollment; a distinct human act from AcceptDial.
	AcceptSweep(ctx context.Context, candidateID, acceptedBy string) error
	// AcceptDial is §4's consent write: flips skills.routing_fidelity to
	// pre_classify + stamps routing_accepted_by/_at/routing_eval_id, and
	// sets the candidate row to 'accepted' — in one transaction so a partial
	// write never leaves a dangling accepted-candidate-but-Static-skill (or
	// vice versa).
	AcceptDial(ctx context.Context, skillID, candidateID, acceptedBy, evalID, vendor, model string) error
	// RevertDial is §4's staleness reversion write: clears
	// skills.routing_fidelity back to 'static' + the consent columns. Called
	// only when R1's own live derivation no longer authorizes the skill's
	// currently-accepted (vendor, model) — see skill_routing_candidates_worker.go.
	RevertDial(ctx context.Context, skillID string) error
	// SkillWorkspaceAndOwner resolves a skill's workspace id (for skill:write
	// authz) and current routing state (fidelity/accepted vendor+model/eval
	// id) in one read.
	SkillRoutingState(ctx context.Context, skillID, collectiveID string) (workspaceID, fidelity, acceptedVendor, acceptedModel, acceptedEvalID string, found bool, err error)
	// WorkspaceOwnerPartner resolves the workspace.owner role assignment —
	// the notify-target for a routing suggestion (no other "skill owner"
	// column exists; ownership is workspace-scoped, ADR-0015).
	WorkspaceOwnerPartner(ctx context.Context, workspaceID string) (partnerID string, found bool, err error)
	// NotifyPartner mirrors skill_gold_store.go's exact insert (notifications
	// + channel_deliveries fan-out) — duplicated rather than shared across
	// packages because the two stores (gold/routing) are independent seams
	// (ADR-0030); the SQL is intentionally identical.
	NotifyPartner(ctx context.Context, collectiveID, partnerID, notificationType, preview string) error
}

// ---------------------------------------------------------------------------
// HTTP handlers.
// ---------------------------------------------------------------------------

// routingCandidateResponse is the JSON shape returned to the web/concierge
// suggestion surfaces.
type routingCandidateResponse struct {
	ID                     string                  `json:"id"`
	SkillID                string                  `json:"skill_id"`
	Status                 string                  `json:"status"`
	WindowCalls            int64                   `json:"window_calls"`
	WindowCost             float64                 `json:"window_cost"`
	CurrentVendor          string                  `json:"current_vendor,omitempty"`
	CurrentModel           string                  `json:"current_model,omitempty"`
	CheapestVendor         string                  `json:"cheapest_vendor,omitempty"`
	CheapestModel          string                  `json:"cheapest_model,omitempty"`
	ProjectedMonthlySaving float64                 `json:"projected_monthly_saving"`
	SweepCostEst           float64                 `json:"sweep_cost_est"`
	CandidateModels        []routingCandidateModel `json:"candidate_models,omitempty"`
	ProvenEvalID           string                  `json:"proven_eval_id,omitempty"`
	ProvenVendor           string                  `json:"proven_vendor,omitempty"`
	ProvenModel            string                  `json:"proven_model,omitempty"`
}

func candidateToResponse(row routingCandidateRow) routingCandidateResponse {
	return routingCandidateResponse{
		ID: row.ID, SkillID: row.SkillID, Status: row.Status,
		WindowCalls: row.WindowCalls, WindowCost: row.WindowCost,
		CurrentVendor: row.CurrentVendor, CurrentModel: row.CurrentModel,
		CheapestVendor: row.CheapestVendor, CheapestModel: row.CheapestModel,
		ProjectedMonthlySaving: row.ProjectedMonthlySaving, SweepCostEst: row.SweepCostEst,
		CandidateModels: row.CandidateModels,
		ProvenEvalID:    row.ProvenEvalID, ProvenVendor: row.ProvenVendor, ProvenModel: row.ProvenModel,
	}
}

// requireSkillWriteOrAdmin authorizes "skill owner or collective admin"
// (ADR-0159 §4's consent gate): skill:write on the skill's workspace, or
// collective:admin on the collective. Writes the response and returns
// ("", false) on denial/error — callers just check ok.
func (s *server) requireSkillWriteOrAdmin(w http.ResponseWriter, r *http.Request, skillID, collectiveID string) (workspaceID string, ok bool) {
	callerID := authctx.PartnerID(r.Context())
	slug := authctx.CollectiveSlug(r.Context())
	workspaceID, _, _, _, _, found, err := s.routingCandidates.SkillRoutingState(r.Context(), skillID, collectiveID)
	if err != nil || !found {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"error": "skill not found in this collective"})
		return "", false
	}
	writeOK, err := s.perms.HasPermission(r.Context(), slug, callerID, "skill:write", "workspace", workspaceID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "permission check failed"})
		return "", false
	}
	if writeOK {
		return workspaceID, true
	}
	adminOK, err := s.perms.HasPermission(r.Context(), slug, callerID, "collective:admin", "collective", collectiveID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "permission check failed"})
		return "", false
	}
	if !adminOK {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"error": "requires skill:write on this skill's workspace, or collective:admin"})
		return "", false
	}
	return workspaceID, true
}

// handleGetRoutingCandidate returns the live candidate row for a skill, if
// any — the suggestion surface's read (web + concierge poll this).
//
// GET /v1/skills/{id}/routing-candidate
func (s *server) handleGetRoutingCandidate(w http.ResponseWriter, r *http.Request) {
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	skillID := r.PathValue("id")
	if _, err := uuid.Parse(skillID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid skill id"})
		return
	}
	row, ok, err := s.routingCandidates.GetCandidate(r.Context(), skillID, collectiveID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not load candidate"})
		return
	}
	if !ok {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"error": "no routing candidate for this skill"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, candidateToResponse(row))
}

// handleAcceptSweep authorizes the sweep's real spend (§5's cost-bearer
// accept — the "--yes" for the eval harness, per the #443 ratified thread).
// Enqueues one Silver run per candidate model, pinned via target_vendor/
// target_model (reusing the exact enqueue path Gold's sweep uses).
//
// POST /v1/skills/{id}/routing-candidate/accept-sweep
func (s *server) handleAcceptSweep(w http.ResponseWriter, r *http.Request) {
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
	// §5's cost-bearer knob decides WHO approves the sweep's real spend —
	// distinct from §4's dial-accept authz (always skill owner/collective
	// admin, requireSkillWriteOrAdmin). 'platform' routes to the operator
	// batch-approval surface (platform model admin, ADR-0149's existing
	// role — the natural fit for "the platform bears + approves this");
	// 'collective'/'partner_confirm' both route to the skill owner/collective
	// admin, matching §5's own description ("the approver is the operator,
	// batch-approving … rather than each collective's Partner approving one
	// at a time" — i.e. the non-platform notches share one authz shape here).
	bearer, capCents, _, err := s.routingCandidates.RoutingSweepSettings(r.Context(), collectiveID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not load sweep settings"})
		return
	}
	if bearer == "platform" {
		ok, err := s.platformAdmins.IsPlatformModelAdmin(r.Context(), authctx.CollectiveSlug(r.Context()), authctx.PartnerID(r.Context()))
		if err != nil {
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "permission check failed"})
			return
		}
		if !ok {
			httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"error": "this collective's sweeps are platform-approved — requires platform model admin"})
			return
		}
	} else if _, ok := s.requireSkillWriteOrAdmin(w, r, skillID, collectiveID); !ok {
		return
	}
	row, ok, err := s.routingCandidates.GetCandidate(r.Context(), skillID, collectiveID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not load candidate"})
		return
	}
	if !ok || row.Status != "suggested" {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"error": "no sweep-eligible candidate (must be status=suggested)"})
		return
	}
	if len(row.CandidateModels) == 0 {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"error": "candidate has no models to sweep"})
		return
	}
	// Per-candidate spend cap (patterned on Gold's monthly cap,
	// skill_gold_store.go GoldSpendCents/skill_gold_worker.go's cap check):
	// the accept authorizes exactly the QUOTED sweep, never an open-ended
	// one — if the quote itself already exceeds the collective's cap, the
	// accept is refused outright rather than silently sweeping a partial,
	// cheaper-than-quoted set (a partial sweep is a different, unconsented
	// spend). The already-spent trailing check (SweepSpentCents) guards a
	// re-accept after a prior partial run, mirroring Gold's read-before-spend.
	if int(row.SweepCostEst*100) > capCents {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"error": "this sweep's estimated cost exceeds the collective's per-candidate cap"})
		return
	}
	spentCents, err := s.routingCandidates.SweepSpentCents(r.Context(), skillID, time.Now().Add(-routingCandidateWindow))
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not check prior sweep spend"})
		return
	}
	if spentCents >= capCents {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"error": "this skill's per-candidate sweep cap is already reached"})
		return
	}
	if err := s.routingCandidates.AcceptSweep(r.Context(), row.ID, callerID); err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not record sweep acceptance"})
		return
	}
	if err := s.routingCandidates.StartSweep(r.Context(), row.ID, len(row.CandidateModels)); err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not start sweep"})
		return
	}
	applied, _, _ := s.resolveThreshold(r.Context(), collectiveID, callerID)
	collectiveSlug := authctx.CollectiveSlug(r.Context())
	for _, m := range row.CandidateModels {
		runID, err := s.silver.InsertSilverRun(r.Context(), silverRunRow{
			SkillID: skillID, CollectiveID: collectiveID, RunBy: callerID, AppliedThreshold: applied, Kind: "silver",
		})
		if err != nil {
			s.logger.Error("routing sweep: insert run failed", "skill", skillID, "vendor", m.Vendor, "model", m.Model, "err", err)
			continue
		}
		if err := s.evalJobs.enqueueSilver(r.Context(), SilverEvalArgs{
			RunID: runID, SkillID: skillID, CollectiveID: collectiveID, CollectiveSlug: collectiveSlug,
			CallerID: callerID, AppliedThreshold: applied, RunKind: "routing",
			TargetVendor: m.Vendor, TargetModel: m.Model, RoutingCandidateID: row.ID,
		}); err != nil {
			s.logger.Error("routing sweep: enqueue failed", "run", runID, "err", err)
			_ = s.silver.CompleteRun(r.Context(), runID, "error", "", "", "", false, json.RawMessage(`{}`))
		}
	}
	httpx.RespondJSON(w, http.StatusAccepted, map[string]string{"status": "sweeping", "models_queued": jsonInt(len(row.CandidateModels))})
}

func jsonInt(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// handleAcceptDial is the SECOND, separate accept (§4): once a sweep has
// proven a cheaper model, the skill owner or collective admin accepts the
// ROUTING suggestion itself, flipping routing_fidelity. Distinct from
// accept-sweep — proving a model costs money; routing on it spends
// reputation, and each needs its own consent (ADR-0159 §4/§5).
//
// POST /v1/skills/{id}/routing-candidate/accept-dial
func (s *server) handleAcceptDial(w http.ResponseWriter, r *http.Request) {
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
	if _, ok := s.requireSkillWriteOrAdmin(w, r, skillID, collectiveID); !ok {
		return
	}
	row, ok, err := s.routingCandidates.GetCandidate(r.Context(), skillID, collectiveID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not load candidate"})
		return
	}
	if !ok || row.Status != "proven" {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"error": "no proven candidate awaiting acceptance"})
		return
	}
	if err := s.routingCandidates.AcceptDial(r.Context(), skillID, row.ID, callerID, row.ProvenEvalID, row.ProvenVendor, row.ProvenModel); err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not accept"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "accepted", "routing_fidelity": routingFidelityPreClassify})
}

// handleDismissRoutingCandidate declines a suggestion at either stage
// (suggested sweep, or proven dial) — a cool-off keeps the detection job
// from re-nagging (§4).
//
// POST /v1/skills/{id}/routing-candidate/dismiss
func (s *server) handleDismissRoutingCandidate(w http.ResponseWriter, r *http.Request) {
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	skillID := r.PathValue("id")
	if _, err := uuid.Parse(skillID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid skill id"})
		return
	}
	if _, ok := s.requireSkillWriteOrAdmin(w, r, skillID, collectiveID); !ok {
		return
	}
	row, ok, err := s.routingCandidates.GetCandidate(r.Context(), skillID, collectiveID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not load candidate"})
		return
	}
	if !ok {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"error": "no routing candidate for this skill"})
		return
	}
	until := time.Now().Add(routingDismissCoolOff)
	if err := s.routingCandidates.SetStatus(r.Context(), row.ID, "dismissed", &until); err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not dismiss"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "dismissed", "cool_off_until": until.UTC().Format(time.RFC3339)})
}
