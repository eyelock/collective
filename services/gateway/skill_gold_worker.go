// Gold sweep — the River PeriodicJob (ADR-0146 §2) that checks every enrolled
// target once an hour and only spends when that target's proof is actually
// stale. The run itself reuses runSilver (skill_silver_worker.go) unchanged;
// this file owns the sweep's due/skip/enqueue decision and the completion
// hook that updates a target's schedule + fires a regression alert.
package main

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/riverqueue/river"

	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// goldSweepInterval resolves the PeriodicJob cadence: 1 hour in production,
// overridable via GOLD_SWEEP_INTERVAL_SECONDS (dev/e2e sets it low so a real
// sweep tick is observable within a test's lifetime — mirrors the logger's
// DEMAND_RETENTION_SWEEP_SECONDS/FORUM_RETENTION_SWEEP_SECONDS pattern).
func goldSweepInterval() time.Duration {
	if v := getenv("GOLD_SWEEP_INTERVAL_SECONDS", ""); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return time.Duration(n) * time.Second
		}
	}
	return time.Hour
}

// GoldSweepArgs is the River periodic job payload — empty, the sweep re-reads
// due state from the DB every tick.
type GoldSweepArgs struct{}

// Kind is River's job-type discriminator.
func (GoldSweepArgs) Kind() string { return "gold_sweep" }

// GoldSweepWorker drives the hourly sweep.
type GoldSweepWorker struct {
	river.WorkerDefaults[GoldSweepArgs]
	srv *server
}

func (w *GoldSweepWorker) Work(ctx context.Context, job *river.Job[GoldSweepArgs]) error {
	return w.srv.runGoldSweep(ctx)
}

// goldSpendCapWindow is the trailing window the monthly cap is checked over
// (ADR-0146 §6 — a rolling 30 days, not a calendar month).
const goldSpendCapWindow = 30 * 24 * time.Hour

// goldUnansweredRetry is how long a target waits after a run that got no full
// set of answers. It is shorter than any cadence, and long enough that a lasting
// failure does not run, and spend, on every sweep.
const goldUnansweredRetry = 24 * time.Hour

// enqueueGoldRun inserts the queued skill_evals row and enqueues the River
// job for one target run — shared by the hourly sweep and the manual
// "Run now" endpoint (skill_gold.go::handleGoldRunTargetNow). hash is the
// content hash observed at decision time (ADR-0146 §2). runBy is the member
// the run is made as: the enrolling member for a scheduled run, the starter for
// a check started by hand, which also carries the payer (ADR-0156 §4). A
// scheduled run has no payer. The pass threshold and the alerts stay with the
// enrolling member either way.
func (s *server) enqueueGoldRun(ctx context.Context, t dueTarget, hash, runBy, payer string) (string, error) {
	threshold, _, _ := s.resolveThreshold(ctx, t.CollectiveID, t.EnrolledBy)
	runID, err := s.silver.InsertSilverRun(ctx, silverRunRow{
		SkillID: t.SkillID, CollectiveID: t.CollectiveID, RunBy: runBy,
		AppliedThreshold: threshold, Kind: "gold", Payer: payer,
	})
	if err != nil {
		return "", fmt.Errorf("insert run: %w", err)
	}
	if err := s.evalJobs.enqueueSilver(ctx, SilverEvalArgs{
		RunID: runID, SkillID: t.SkillID, CollectiveID: t.CollectiveID,
		CallerID: runBy, EnrolledBy: t.EnrolledBy, AppliedThreshold: threshold, RunKind: "gold",
		TargetVendor: t.Vendor, TargetModel: t.Model,
		GoldTargetID: t.TargetID, GoldContentHash: hash, Payer: payer,
	}); err != nil {
		_ = s.silver.CompleteRun(ctx, runID, evals.StatusError, "", "", "", false, nil)
		return runID, fmt.Errorf("enqueue: %w", err)
	}
	return runID, nil
}

// runGoldSweep checks every due target: unchanged content → skip for free and
// advance the schedule; changed → enqueue a real run (unless the skill's
// shared Gold spend cap is already exhausted, in which case it skips and
// alerts instead of silently degrading or overspending).
func (s *server) runGoldSweep(ctx context.Context) error {
	due, err := s.gold.DueTargets(ctx, time.Now())
	if err != nil {
		return err
	}
	// One answer per skill: its targets share the enrollment.
	stopped := map[string]bool{}
	for _, t := range due {
		if stopped[t.SkillID] {
			continue
		}
		hash, found, err := s.gold.SkillContentHash(ctx, t.SkillID, t.CollectiveID)
		if err != nil {
			s.logger.Error("gold sweep: content hash failed", "skill", t.SkillID, "err", err)
			continue
		}
		if !found {
			// The skill is gone — leave the target as-is; RemoveTarget/Unenroll
			// is the explicit cleanup path, the sweep doesn't guess at intent.
			continue
		}
		allowed, err := s.memberCanWriteSkill(ctx, t.SkillID, t.CollectiveID, t.EnrolledBy)
		if err != nil {
			// Unknown is not permission to spend; the next sweep asks again.
			s.logger.Error("gold sweep: access check failed", "skill", t.SkillID, "err", err)
			continue
		}
		if !allowed {
			stopped[t.SkillID] = true
			s.stopGoldChecks(ctx, t)
			continue
		}
		if hash == t.LastHash {
			if err := s.gold.MarkTargetSkipped(ctx, t.TargetID, t.SkillID, t.CollectiveID, t.Vendor, t.Model, hash, t.CadenceDays); err != nil {
				s.logger.Error("gold sweep: mark skipped failed", "target", t.TargetID, "err", err)
			}
			continue
		}

		spent, err := s.gold.GoldSpendCents(ctx, t.SkillID, time.Now().Add(-goldSpendCapWindow))
		if err != nil {
			s.logger.Error("gold sweep: spend check failed", "skill", t.SkillID, "err", err)
			continue
		}
		if spent >= t.SpendCapCents {
			// Cap reached — skip this run (next_check_at untouched, so the
			// next hourly sweep retries once trailing spend rolls back under
			// the cap) and alert instead of silently skipping forever.
			preview := fmt.Sprintf("Gold checks on %q are paused — this month's spend cap has been reached.", t.SkillName)
			if err := s.gold.NotifyPartner(ctx, t.CollectiveID, t.EnrolledBy, "skill.gold.cap_reached", preview); err != nil {
				s.logger.Error("gold sweep: cap-reached notify failed", "skill", t.SkillID, "err", err)
			}
			continue
		}

		if _, err := s.enqueueGoldRun(ctx, t, hash, t.EnrolledBy, ""); err != nil {
			s.logger.Error("gold sweep: enqueue failed", "target", t.TargetID, "err", err)
		}
	}
	return nil
}

// stopGoldChecks pauses an enrollment whose enrolling member can no longer
// write to the skill, and tells them. A paused enrollment is not swept again, so
// they are told once; resuming it is theirs to do.
func (s *server) stopGoldChecks(ctx context.Context, t dueTarget) {
	paused := true
	if err := s.gold.PatchEnrollment(ctx, t.SkillID, t.CollectiveID, goldPatchRequest{Paused: &paused}, ""); err != nil {
		s.logger.Error("gold sweep: pause failed", "skill", t.SkillID, "err", err)
		return
	}
	preview := fmt.Sprintf("Gold checks on %q are paused — you can no longer edit this skill.", t.SkillName)
	if err := s.gold.NotifyPartner(ctx, t.CollectiveID, t.EnrolledBy, "skill.gold.access_lost", preview); err != nil {
		s.logger.Error("gold sweep: access-lost notify failed", "skill", t.SkillID, "err", err)
	}
}

// finishGoldRun runs after a gold-kind run completes (called from runSilver,
// skill_silver_worker.go) — updates the target's schedule/hash and fires a
// regression alert if warranted (ADR-0146 §5/§8). Errors are logged, not
// propagated: the eval run itself already succeeded and its own River job
// should not retry over a bookkeeping failure.
//
// An 'error' run is one with an unanswered model call: it sends no alert and does
// not stamp the content hash, so the target is checked again.
func (s *server) finishGoldRun(ctx context.Context, args SilverEvalArgs, currentPassRate float64, currentStatus string) {
	if currentStatus == evals.StatusError {
		// A retry is a new check on the enrolling member's key, so a run another
		// member started does not bring one forward.
		if args.EnrolledBy != "" && args.CallerID != args.EnrolledBy {
			return
		}
		if err := s.gold.RetryTargetLater(ctx, args.GoldTargetID, goldUnansweredRetry); err != nil {
			s.logger.Error("gold: retry scheduling failed", "target", args.GoldTargetID, "err", err)
		}
		return
	}
	prevRate, prevStatus, prevMarker, hadPrev, err := s.gold.PreviousGoldPassRate(ctx, args.SkillID, args.TargetVendor, args.TargetModel, args.RunID)
	if err != nil {
		s.logger.Error("gold: previous pass-rate lookup failed", "skill", args.SkillID, "err", err)
	}

	if err := s.gold.MarkTargetRun(ctx, args.GoldTargetID, args.GoldContentHash, targetCadenceDaysOrDefault(ctx, s, args)); err != nil {
		s.logger.Error("gold: mark target run failed", "target", args.GoldTargetID, "err", err)
	}

	if !hadPrev {
		return // first real run for this target — nothing to regress from.
	}
	// The flag holds until the target recovers: a run that follows a regressed
	// one is compared with the result from before the drop, not with the drop.
	baseRate, baseStatus := prevRate, prevStatus
	if rate, status, ok := parseGoldRegressedMarker(prevMarker); ok {
		baseRate, baseStatus = rate, status
	}
	if goldRegressed(baseRate, currentPassRate, baseStatus, currentStatus) {
		if err := s.gold.MarkRunRegressed(ctx, args.RunID, goldRegressedMarker(baseRate, baseStatus)); err != nil {
			s.logger.Error("gold: mark run regressed failed", "run", args.RunID, "err", err)
		}
	}
	// The alert is for a new drop only, so it compares with the previous run.
	if !goldRegressed(prevRate, currentPassRate, prevStatus, currentStatus) {
		return
	}
	preview := fmt.Sprintf("Gold regression on %s/%s: pass rate dropped from %.0f%% to %.0f%%.",
		args.TargetVendor, args.TargetModel, prevRate*100, currentPassRate*100)
	if err := s.gold.NotifyPartner(ctx, args.CollectiveID, args.alertPartner(), "skill.gold.regressed", preview); err != nil {
		s.logger.Error("gold: regression notify failed", "skill", args.SkillID, "err", err)
	}
}

// targetCadenceDaysOrDefault re-resolves the enrollment's cadence for
// MarkTargetRun's next_check_at — the run's own args don't carry it (only the
// sweep's insert path needs it upfront); a lookup miss falls back to the
// platform default rather than failing the whole completion.
func targetCadenceDaysOrDefault(ctx context.Context, s *server, args SilverEvalArgs) int {
	enr, _, found, err := s.gold.GetEnrollment(ctx, args.SkillID, args.CollectiveID)
	if err != nil || !found {
		return 7
	}
	return enr.CadenceDays
}
