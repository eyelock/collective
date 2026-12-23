package main

import (
	"context"
	"log/slog"
	"time"
)

// startProjectionIntegrityCheck launches the projection-integrity sweep loop
// (ADR-0129), mirroring the retention sweeps. It watches the two ways metering
// spend can vanish without a trace — events dead-lettered, and processed
// llm.usage events that never reached the llm_usage ledger — and logs them, so a
// metering regression is observable rather than discovered by a confused Partner
// staring at a $0 cost page (the Bug #1 failure mode). <= 0 disables the sweep.
func startProjectionIntegrityCheck(ctx context.Context, logger *slog.Logger, store outboxStore) {
	sweepSecs := getenvInt("LOGGER_INTEGRITY_SWEEP_SECONDS", 300)
	logger.Info("projection integrity check configured", "sweep_secs", sweepSecs)
	go runIntegritySweeps(ctx, logger, store, sweepSecs)
}

// runIntegritySweeps sweeps once at startup, then every sweepSecs, until ctx is
// cancelled. The body is intentionally thin — the logic lives in sweepIntegrity.
func runIntegritySweeps(ctx context.Context, logger *slog.Logger, store outboxStore, sweepSecs int) {
	if sweepSecs <= 0 {
		return
	}
	sweepIntegrity(ctx, logger, store)
	ticker := time.NewTicker(time.Duration(sweepSecs) * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweepIntegrity(ctx, logger, store)
		}
	}
}

// sweepIntegrity reports the two silent-loss counts. A clean sweep logs nothing,
// keeping steady-state quiet; a breach logs a single WARN with both counts —
// actionable but not a logger fault, so alerting hooks key off the message +
// nonzero values. Errors are logged, not fatal — a failed sweep retries next tick.
func sweepIntegrity(ctx context.Context, logger *slog.Logger, store outboxStore) {
	dead, unprojected, err := store.IntegrityCounts(ctx)
	if err != nil {
		logger.Error("integrity sweep failed", "err", err)
		return
	}
	if dead > 0 || unprojected > 0 {
		logger.Warn("outbox projection integrity breach",
			"dead_lettered", dead,
			"llm_usage_unprojected", unprojected)
	}
}
