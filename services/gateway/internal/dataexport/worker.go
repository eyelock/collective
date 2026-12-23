// Data export River worker + cleanup sweep (#326). Mirrors
// skill_silver_worker.go's shape (job Kind, WorkerDefaults, Work() delegates
// to a Deps method) and skill_gold_worker.go's PeriodicJob shape for the
// expiry sweep.
package dataexport

import (
	"context"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/eyelock/collective/libs/env"
)

// RiverEnqueuer is the production Enqueuer, backed by a real River client.
type RiverEnqueuer struct{ Client *river.Client[pgx.Tx] }

func (e RiverEnqueuer) EnqueueExport(ctx context.Context, args Args) error {
	_, err := e.Client.Insert(ctx, args, nil)
	return err
}

// Worker drives one export job.
type Worker struct {
	river.WorkerDefaults[Args]
	Deps *Deps
}

// Timeout bounds one export — gathering five domains plus zipping is fast,
// but generous to survive a busy pool.
func (w *Worker) Timeout(*river.Job[Args]) time.Duration {
	return 2 * time.Minute
}

func (w *Worker) Work(ctx context.Context, job *river.Job[Args]) error {
	return w.Deps.RunDataExport(ctx, job.Args)
}

// CleanupArgs is the River periodic job payload for the expiry sweep — empty,
// it re-reads due state (expires_at) from the DB every tick.
type CleanupArgs struct{}

// Kind is River's job-type discriminator.
func (CleanupArgs) Kind() string { return "data_export_cleanup" }

// CleanupWorker deletes export rows (and their blobs) past expires_at.
type CleanupWorker struct {
	river.WorkerDefaults[CleanupArgs]
	Deps *Deps
}

func (w *CleanupWorker) Work(ctx context.Context, job *river.Job[CleanupArgs]) error {
	n, err := w.Deps.Store.CleanupExpired(ctx)
	if err != nil {
		w.Deps.Logger.Error("data export cleanup failed", "err", err)
		return err
	}
	if n > 0 {
		w.Deps.Logger.Info("data export cleanup: expired archives removed", "count", n)
	}
	return nil
}

// CleanupInterval resolves the sweep cadence: 1 hour in production,
// overridable via DATA_EXPORT_CLEANUP_INTERVAL_SECONDS (mirrors
// GOLD_SWEEP_INTERVAL_SECONDS — dev/e2e sets it low so a sweep tick is
// observable within a test's lifetime).
func CleanupInterval() time.Duration {
	if v := env.Get("DATA_EXPORT_CLEANUP_INTERVAL_SECONDS", ""); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return time.Duration(n) * time.Second
		}
	}
	return time.Hour
}
