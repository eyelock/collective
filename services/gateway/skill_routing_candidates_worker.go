// skill_routing_candidates_worker.go — the River PeriodicJob that drives
// ADR-0159 §3's detection trigger + §4's staleness re-suggest (issue #503).
// Mirrors skill_gold_worker.go's exact shape: a periodic sweep over a
// worklist, a due/skip/act decision per item, and a completion hook called
// from runSilver when a pinned sweep run finishes.
package main

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/riverqueue/river"

	"github.com/eyelock/collective/libs/httpx"
)

// routingCandidateInterval resolves the PeriodicJob cadence — 1 hour in
// production, overridable via ROUTING_CANDIDATE_INTERVAL_SECONDS (e2e sets
// it low, mirroring goldSweepInterval/GOLD_SWEEP_INTERVAL_SECONDS).
func routingCandidateInterval() time.Duration {
	if v := getenv("ROUTING_CANDIDATE_INTERVAL_SECONDS", ""); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return time.Duration(n) * time.Second
		}
	}
	return time.Hour
}

// RoutingCandidateArgs is the River periodic job payload — empty, the sweep
// re-reads the detection universe from the DB every tick.
type RoutingCandidateArgs struct{}

// Kind is River's job-type discriminator.
func (RoutingCandidateArgs) Kind() string { return "routing_candidate_sweep" }

// RoutingCandidateWorker drives the periodic detection + staleness pass.
type RoutingCandidateWorker struct {
	river.WorkerDefaults[RoutingCandidateArgs]
	srv *server
}

func (w *RoutingCandidateWorker) Work(ctx context.Context, job *river.Job[RoutingCandidateArgs]) error {
	return w.srv.runRoutingCandidateSweep(ctx)
}

// handleRoutingCandidateSweepNow runs the detection+staleness tick
// synchronously, on demand — token-gated and disabled (404) unless
// ROUTING_CANDIDATE_SWEEP_TOKEN is set, exactly Gold's handleGoldSweepNow
// pattern (skill_gold.go) so e2e can force a tick instead of an hourly wait.
//
// POST /v1/internal/routing-candidate-sweep
func (s *server) handleRoutingCandidateSweepNow(w http.ResponseWriter, r *http.Request) {
	if s.routingCandidateSweepToken == "" {
		http.NotFound(w, r)
		return
	}
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(got), []byte(s.routingCandidateSweepToken)) != 1 {
		http.NotFound(w, r)
		return
	}
	if err := s.runRoutingCandidateSweep(r.Context()); err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "sweep failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "swept"})
}

// runRoutingCandidateSweep is the whole detection + staleness tick (ADR-0159
// §3-§5): for every (skill, collective) with an authored eval suite enabled
// somewhere, re-check an ACCEPTED dial's evidence first (§4 staleness — this
// takes priority so a dark dial is made visible before anything else runs
// for that skill this tick), then — for a skill with no live
// candidate/dismissed-cooled-off/just-reverted-stale row — recompute the
// trigger math and (re-)surface a sweep suggestion when it clears.
func (s *server) runRoutingCandidateSweep(ctx context.Context) error {
	if s.routingCandidates == nil || s.skillRouting == nil {
		return nil
	}
	universe, err := s.routingCandidates.CandidateUniverse(ctx)
	if err != nil {
		return err
	}
	since := time.Now().Add(-routingCandidateWindow)
	for _, ref := range universe {
		existing, found, err := s.routingCandidates.GetCandidate(ctx, ref.SkillID, ref.CollectiveID)
		if err != nil {
			s.logger.Error("routing candidates: load failed", "skill", ref.SkillID, "err", err)
			continue
		}

		if found && existing.Status == "accepted" {
			s.checkDialStaleness(ctx, ref.SkillID, ref.CollectiveID, existing)
			continue
		}
		if found && existing.Status == "sweeping" {
			continue // completion hook (finishRoutingSweepRun) owns this state
		}
		if found && existing.Status == "suggested" {
			continue // awaiting a human accept/dismiss — the job doesn't re-nag
		}
		if found && existing.Status == "dismissed" {
			if existing.DismissedUntil == nil || existing.DismissedUntil.After(time.Now()) {
				continue // still cooling off
			}
			// Cool-off elapsed — fall through and re-evaluate with fresh evidence.
		}
		if found && existing.Status == "proven" {
			continue // awaiting the separate dial-accept/dismiss — see handleAcceptDial
		}

		s.detectRoutingCandidate(ctx, ref, since)
	}
	return nil
}

// detectRoutingCandidate runs the §3 trigger math for one skill and, when it
// clears, (re-)surfaces a sweep suggestion. Never errors the whole sweep on
// one skill's failure — logged and skipped, matching Gold's per-item
// tolerance.
func (s *server) detectRoutingCandidate(ctx context.Context, ref routingSkillRef, since time.Time) {
	calls, cost, err := s.routingCandidates.WindowStats(ctx, ref.SkillID, ref.CollectiveID, since)
	if err != nil {
		s.logger.Error("routing candidates: window stats failed", "skill", ref.SkillID, "err", err)
		return
	}
	curVendor, curModel, curRate, servedFound, err := s.routingCandidates.CurrentServingModel(ctx, ref.SkillID, ref.CollectiveID, since)
	if err != nil {
		s.logger.Error("routing candidates: current model failed", "skill", ref.SkillID, "err", err)
		return
	}
	if !servedFound {
		return // nothing served this skill in the window — genuinely cold.
	}
	catalogue, err := s.catalogueRatedModels(ctx)
	if err != nil {
		s.logger.Error("routing candidates: catalogue load failed", "err", err)
		return
	}
	candidates := cheapestCandidates(catalogue, curVendor, curModel, curRate, maxCandidateModels)
	ratio := 1.0
	var cheapVendor, cheapModel string
	if len(candidates) > 0 {
		ratio = priceRatio(candidates[0].Rate, curRate)
		cheapVendor, cheapModel = candidates[0].Vendor, candidates[0].Model
	}
	saving := projectedMonthlySaving(cost, ratio)

	evalCalls, evalAvg, err := s.routingCandidates.EvalCostHistory(ctx, ref.SkillID, ref.CollectiveID)
	if err != nil {
		s.logger.Error("routing candidates: eval cost history failed", "skill", ref.SkillID, "err", err)
		return
	}
	perCase := perCaseCostEstimate(evalCalls, evalAvg)
	sweepCost := sweepCostEstimate(ref.NCases, len(candidates), perCase)

	if !isRoutingCandidate(ref.NCases, len(candidates), saving, sweepCost) {
		return // trigger doesn't clear — cold or unprofitable-to-prove, by construction (§3 YAGNI).
	}

	models := make([]routingCandidateModel, len(candidates))
	for i, c := range candidates {
		models[i] = routingCandidateModel(c)
	}
	row := routingCandidateRow{
		SkillID: ref.SkillID, CollectiveID: ref.CollectiveID,
		WindowCalls: calls, WindowCost: cost,
		CurrentVendor: curVendor, CurrentModel: curModel,
		CheapestVendor: cheapVendor, CheapestModel: cheapModel, CheapestPriceRatio: ratio,
		ProjectedMonthlySaving: saving, SweepCostEst: sweepCost, CandidateModels: models,
	}
	id, err := s.routingCandidates.UpsertCandidate(ctx, row)
	if err != nil {
		s.logger.Error("routing candidates: upsert failed", "skill", ref.SkillID, "err", err)
		return
	}
	if err := s.routingCandidates.SetStatus(ctx, id, "suggested", nil); err != nil {
		s.logger.Error("routing candidates: transition to suggested failed", "candidate", id, "err", err)
		return
	}
	s.notifyRoutingSuggestion(ctx, ref.SkillID, ref.CollectiveID, fmt.Sprintf(
		"Skill served ~%d calls (~$%.2f) in the last 30 days on %s/%s. A ~$%.2f sweep against %d cheaper model(s) could prove ~$%.2f/mo in savings.",
		calls, cost, curVendor, curModel, sweepCost, len(candidates), saving,
	))
}

// catalogueRatedModels loads the enabled, non-retired, priced catalogue as
// blended-rate rows — cheapestCandidates' pure input.
func (s *server) catalogueRatedModels(ctx context.Context) ([]ratedModel, error) {
	if s.llmDispatch == nil {
		return nil, nil
	}
	models, err := s.llmDispatch.ListLLMModels(ctx, ListLLMModelsOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]ratedModel, 0, len(models))
	for _, m := range models {
		if !m.Priced {
			continue
		}
		out = append(out, ratedModel{Vendor: m.Vendor, Model: m.Model, Rate: m.InputPerMTok + m.OutputPerMTok})
	}
	return out, nil
}

// checkDialStaleness is §4's re-consent-by-silence made VISIBLE: an accepted
// dial's authorizing evidence lives entirely in R1's live derivation
// (skill_routing.go's deriveRoutingTargets, fed by the exact same
// skillRoutingStore this reads). "Stale" here means the evidence that
// authorized this dial no longer holds AT ALL — the row's content hash no
// longer matches (skill edited), the row's model was retired/disabled, or the
// row no longer clears the collective's live min_case_count. It deliberately
// does NOT mean "no longer cheapest": since R1's fix, deriveRoutingTargets
// returns every qualifying candidate per skill, not one winner, precisely so
// that "still qualifies" and "still cheapest" are distinguishable — a newer,
// cheaper passer showing up is a reason to SUGGEST a switch (handled by
// finishRoutingSweepRun's MarkProven path), not a reason to revert an
// already-accepted, still-valid dial back to Static. So staleness is judged
// by set membership: is the accepted eval id still ANYWHERE in this skill's
// qualifying candidate slice? If yes, the dial's authorization still holds
// and there is nothing to revert. Only when it drops out of the set entirely
// — or nothing qualifies at all — does the dial silently going dark get
// turned into an explicit reversion + a fresh candidate row so a new
// suggestion can follow.
func (s *server) checkDialStaleness(ctx context.Context, skillID, collectiveID string, candidate routingCandidateRow) {
	_, fidelity, _, _, acceptedEvalID, found, err := s.routingCandidates.SkillRoutingState(ctx, skillID, collectiveID)
	if err != nil || !found || fidelity != routingFidelityPreClassify || acceptedEvalID == "" {
		return // nothing accepted right now — not this job's concern.
	}
	rows, err := s.skillRouting.RoutingCandidateRows(ctx, []string{skillID}, collectiveID)
	if err != nil {
		s.logger.Debug("routing candidates: staleness check load failed", "skill", skillID, "err", err)
		return
	}
	hashes, err := s.skillRouting.CurrentContentHashes(ctx, []string{skillID}, collectiveID)
	if err != nil {
		s.logger.Debug("routing candidates: staleness hash load failed", "skill", skillID, "err", err)
		return
	}
	minCases, err := s.skillRouting.MinCaseCount(ctx, collectiveID)
	if err != nil {
		s.logger.Debug("routing candidates: staleness min-case load failed", "skill", skillID, "err", err)
		return
	}
	candidates := deriveRoutingTargets(rows, hashes, minCases)
	for _, t := range candidates[skillID] {
		if t.EvalID == acceptedEvalID {
			return // the exact evidence that authorized this dial still qualifies — not stale.
		}
	}
	if err := s.routingCandidates.RevertDial(ctx, skillID); err != nil {
		s.logger.Error("routing candidates: stale reversion failed", "skill", skillID, "err", err)
		return
	}
	if err := s.routingCandidates.SetStatus(ctx, candidate.ID, "stale", nil); err != nil {
		s.logger.Error("routing candidates: stale status write failed", "candidate", candidate.ID, "err", err)
		return
	}
	s.notifyRoutingSuggestion(ctx, skillID, collectiveID,
		"This skill's routing dial reverted to its pinned model — the evidence that authorized it no longer holds (edited content, a retired model, or a new cheaper passer). Static is in effect until re-proven.")
}

// notifyRoutingSuggestion surfaces a routing event to the skill's workspace
// owner (the closest thing to a "skill owner" partner — ownership is
// workspace-scoped, ADR-0015; no per-skill owner column exists). A missing
// owner (no workspace.owner role assignment yet) degrades to a log line,
// never an error — the candidate/dial state is already durably written.
func (s *server) notifyRoutingSuggestion(ctx context.Context, skillID, collectiveID, preview string) {
	workspaceID, _, _, _, _, found, err := s.routingCandidates.SkillRoutingState(ctx, skillID, collectiveID)
	if err != nil || !found {
		return
	}
	ownerID, found, err := s.routingCandidates.WorkspaceOwnerPartner(ctx, workspaceID)
	if err != nil {
		s.logger.Error("routing candidates: owner lookup failed", "skill", skillID, "err", err)
		return
	}
	if !found {
		s.logger.Info("routing candidates: suggestion has no workspace owner to notify", "skill", skillID)
		return
	}
	if err := s.routingCandidates.NotifyPartner(ctx, collectiveID, ownerID, "skill.routing.suggested", preview); err != nil {
		s.logger.Error("routing candidates: notify failed", "skill", skillID, "err", err)
	}
}

// finishRoutingSweepRun runs after a routing-kind Silver run completes
// (called from runSilver, skill_silver_worker.go). Once every run this sweep
// enqueued is terminal, it re-derives the skill's routable bar exactly the
// way R1's live resolver does (deriveRoutingTargets fed by the same
// skillRoutingStore) — this newly-completed row is now IN that store's
// result set, so if it (or any sibling sweep run) passed and is cheapest, the
// candidate flips to 'proven' with the winning eval as evidence. No
// qualifying target after every run is terminal is treated as a null
// result — dismissed with the standard cool-off, exactly like a
// human-declined suggestion, rather than a distinct "failed" state (the ADR
// draws no line between "proved false" and "not worth re-asking yet").
func (s *server) finishRoutingSweepRun(ctx context.Context, args SilverEvalArgs) {
	if args.RoutingCandidateID == "" {
		return
	}
	done, total, err := s.routingCandidates.RecordSweepRunDone(ctx, args.RoutingCandidateID)
	if err != nil {
		s.logger.Error("routing sweep: record run done failed", "candidate", args.RoutingCandidateID, "err", err)
		return
	}

	rows, err := s.skillRouting.RoutingCandidateRows(ctx, []string{args.SkillID}, args.CollectiveID)
	if err != nil {
		s.logger.Error("routing sweep: derivation load failed", "skill", args.SkillID, "err", err)
		return
	}
	hashes, err := s.skillRouting.CurrentContentHashes(ctx, []string{args.SkillID}, args.CollectiveID)
	if err != nil {
		s.logger.Error("routing sweep: hash load failed", "skill", args.SkillID, "err", err)
		return
	}
	minCases, err := s.skillRouting.MinCaseCount(ctx, args.CollectiveID)
	if err != nil {
		s.logger.Error("routing sweep: min-case load failed", "skill", args.SkillID, "err", err)
		return
	}
	// Single-skill winner: deriveRoutingTargets returns every qualifying
	// candidate cheapest-first, so index 0 is this skill's cheapest passer —
	// exactly what a sweep is trying to prove.
	best := deriveRoutingTargets(rows, hashes, minCases)
	if candidates := best[args.SkillID]; len(candidates) > 0 {
		target := candidates[0]
		if err := s.routingCandidates.MarkProven(ctx, args.RoutingCandidateID, target.EvalID, target.Vendor, target.Model); err != nil {
			s.logger.Error("routing sweep: mark proven failed", "candidate", args.RoutingCandidateID, "err", err)
			return
		}
		s.notifyRoutingSuggestion(ctx, args.SkillID, args.CollectiveID, fmt.Sprintf(
			"The sweep proved %s/%s passes this skill's own evals at a lower cost — accept to route to it.", target.Vendor, target.Model))
		return
	}
	if done < total {
		return // still waiting on sibling runs — don't dismiss prematurely.
	}
	until := time.Now().Add(routingDismissCoolOff)
	if err := s.routingCandidates.SetStatus(ctx, args.RoutingCandidateID, "dismissed", &until); err != nil {
		s.logger.Error("routing sweep: dismiss-on-no-proof failed", "candidate", args.RoutingCandidateID, "err", err)
	}
}
