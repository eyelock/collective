package main

import (
	"context"
	"log/slog"
	"time"
)

// startDemandRetention reads the retention config from the environment and
// launches the sweep loop on a goroutine (ADR-0035). Kept out of main() so the
// config + spawn is unit-testable; main() just calls it once.
func startDemandRetention(ctx context.Context, logger *slog.Logger, store outboxStore) {
	days := getenvInt("DEMAND_RETENTION_DAYS", 90)
	sweepSecs := getenvInt("DEMAND_RETENTION_SWEEP_SECONDS", 3600)
	logger.Info("demand retention configured", "days", days, "sweep_secs", sweepSecs)
	go runRetentionSweeps(ctx, logger, store, days, sweepSecs)
}

// runRetentionSweeps enforces demand-signal retention (ADR-0035): a sweep at
// startup, then one every sweepSecs, until ctx is cancelled. retentionDays <= 0
// disables retention entirely (the logger keeps signals forever). The loop body
// is intentionally thin — the deletable logic lives in sweepDemand.
func runRetentionSweeps(ctx context.Context, logger *slog.Logger, store outboxStore, retentionDays, sweepSecs int) {
	if retentionDays <= 0 {
		return
	}
	sweepDemand(ctx, logger, store, retentionDays) // enforce immediately at startup
	ticker := time.NewTicker(time.Duration(sweepSecs) * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweepDemand(ctx, logger, store, retentionDays)
		}
	}
}

// sweepDemand hard-deletes demand_signals older than the retention window
// (ADR-0035). Errors are logged, not fatal — a failed sweep retries next tick.
func sweepDemand(ctx context.Context, logger *slog.Logger, store outboxStore, retentionDays int) {
	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays)
	n, err := store.PruneDemandSignals(ctx, cutoff)
	if err != nil {
		logger.Error("demand retention sweep failed", "err", err)
		return
	}
	if n > 0 {
		logger.Info("pruned demand_signals", "removed", n, "older_than", cutoff.Format(time.RFC3339))
	}
}

// startForumRetention reads the archived-forum retention config from the
// environment and launches its sweep loop (ADR-0090) — the second tenant of
// the ADR-0035 pattern. Default 180 days: archiving is a deliberate act whose
// point is the retained audit trail, so it gets half a year of grace before
// the hard delete; <= 0 disables.
func startForumRetention(ctx context.Context, logger *slog.Logger, store outboxStore) {
	days := getenvInt("FORUM_RETENTION_DAYS", 180)
	sweepSecs := getenvInt("FORUM_RETENTION_SWEEP_SECONDS", 3600)
	logger.Info("forum retention configured", "days", days, "sweep_secs", sweepSecs)
	go runForumRetentionSweeps(ctx, logger, store, days, sweepSecs)
}

// runForumRetentionSweeps mirrors runRetentionSweeps for archived forums:
// one sweep at startup, then one every sweepSecs, until ctx is cancelled.
func runForumRetentionSweeps(ctx context.Context, logger *slog.Logger, store outboxStore, retentionDays, sweepSecs int) {
	if retentionDays <= 0 {
		return
	}
	sweepForums(ctx, logger, store, retentionDays)
	ticker := time.NewTicker(time.Duration(sweepSecs) * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweepForums(ctx, logger, store, retentionDays)
		}
	}
}

// sweepForums hard-deletes forums archived longer than the retention window
// (ADR-0090), with their discussion tree and no-FK references. Errors are
// logged, not fatal — a failed sweep retries next tick.
func sweepForums(ctx context.Context, logger *slog.Logger, store outboxStore, retentionDays int) {
	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays)
	n, err := store.PruneArchivedForums(ctx, cutoff)
	if err != nil {
		logger.Error("forum retention sweep failed", "err", err)
		return
	}
	if n > 0 {
		logger.Info("pruned archived forums", "removed", n, "archived_before", cutoff.Format(time.RFC3339))
	}
}
