// Security scan River worker (ADR-0145 §2/§4). One job per adapter: load the
// skill, render it to a bundle, run the adapter, persist its result, and on
// completing the LAST outstanding result for the scan, finalise the parent
// with the worst-case-aggregate verdict — the same fan-out-then-join shape as
// the adversarial-verify pattern, joined over River instead of in-process.
package main

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// SecurityScanArgs is the River job payload — one per adapter per scan.
// IsShadow (ADR-0181 §Slice 3) routes the worker to load a staged import
// candidate instead of the live skill row; false for every ordinary scan.
type SecurityScanArgs struct {
	ScanID       string `json:"scan_id"`
	SkillID      string `json:"skill_id"`
	CollectiveID string `json:"collective_id"`
	Adapter      string `json:"adapter"`
	IsShadow     bool   `json:"is_shadow,omitempty"`
	// VersionID is the version the scan examines, frozen at request time
	// (ADR-0186 §2); empty only for a shadow scan.
	VersionID string `json:"version_id,omitempty"`
}

// Kind is River's job-type discriminator.
func (SecurityScanArgs) Kind() string { return "security_scan" }

// securityJobEnqueuer is the River seam: the submit handler enqueues; tests fake it.
type securityJobEnqueuer interface {
	enqueueSecurityScan(ctx context.Context, args SecurityScanArgs) error
}

// riverSecurityEnqueuer is the production securityJobEnqueuer.
type riverSecurityEnqueuer struct{ client *river.Client[pgx.Tx] }

func (e riverSecurityEnqueuer) enqueueSecurityScan(ctx context.Context, args SecurityScanArgs) error {
	_, err := e.client.Insert(ctx, args, nil)
	return err
}

// SecurityScanWorker drives one adapter's leg of a scan.
type SecurityScanWorker struct {
	river.WorkerDefaults[SecurityScanArgs]
	srv *server
}

// Timeout bounds one adapter run — generous for a Docker/Python cold start +
// static analysis pass; static-only scans should land well inside this.
func (w *SecurityScanWorker) Timeout(*river.Job[SecurityScanArgs]) time.Duration {
	return 5 * time.Minute
}

// Work is River's entry point.
func (w *SecurityScanWorker) Work(ctx context.Context, job *river.Job[SecurityScanArgs]) error {
	return w.srv.runSecurityScan(ctx, job.Args)
}

// runSecurityScan executes one adapter leg end to end, then finalises the
// parent scan if this was the last outstanding adapter.
func (s *server) runSecurityScan(ctx context.Context, args SecurityScanArgs) error {
	var adapter SecurityAdapter
	for _, a := range s.securityAdapters() {
		if a.Name() == args.Adapter {
			adapter = a
			break
		}
	}
	if adapter == nil {
		s.logger.Error("security: unknown adapter", "adapter", args.Adapter, "scan", args.ScanID)
		return s.finishResult(ctx, args, AdapterResult{Status: evals.StatusError, ErrMessage: "unknown adapter"})
	}

	var sk evalSkillData
	var ok bool
	if args.IsShadow {
		// Shadow scans examine a staged import candidate, never the live skill
		// row (ADR-0181 §Slice 3) — the thing vetted must be the thing that
		// would install, not what's currently running.
		sk, ok = s.shadowCandidates.loadStagedCandidate(ctx, args.SkillID)
	} else {
		sk, ok = s.evalLoader.loadSkillVersion(ctx, args.SkillID, args.CollectiveID, args.VersionID)
	}
	if !ok {
		s.logger.Error("security: skill load failed", "scan", args.ScanID, "skill", args.SkillID, "shadow", args.IsShadow)
		return s.finishResult(ctx, args, AdapterResult{Status: evals.StatusError, ErrMessage: "skill could not be loaded"})
	}
	bundle, err := buildSkillBundle(sk)
	if err != nil {
		return s.finishResult(ctx, args, AdapterResult{Status: evals.StatusError, ErrMessage: "could not render skill bundle"})
	}

	_ = s.securityScans.UpdateResultRunning(ctx, args.ScanID, args.Adapter)
	result := adapter.Scan(ctx, bundle, args.CollectiveID)
	return s.finishResult(ctx, args, result)
}

// finishResult persists this adapter's terminal result, then finalises the
// parent scan if no adapter for it is still pending — the join half of the
// fan-out (ADR-0145 §2).
func (s *server) finishResult(ctx context.Context, args SecurityScanArgs, result AdapterResult) error {
	if err := s.securityScans.CompleteResult(ctx, args.ScanID, args.Adapter, result); err != nil {
		s.logger.Error("security: persist result failed", "scan", args.ScanID, "adapter", args.Adapter, "err", err)
		return err // transient — let River retry
	}
	pending, err := s.securityScans.PendingResultCount(ctx, args.ScanID)
	if err != nil {
		s.logger.Error("security: pending count failed", "scan", args.ScanID, "err", err)
		return nil // the result is saved; a stuck "running" parent is recoverable manually, not worth retrying this job
	}
	if pending == 0 {
		if err := s.securityScans.FinalizeScan(ctx, args.ScanID); err != nil {
			s.logger.Error("security: finalize failed", "scan", args.ScanID, "err", err)
		} else {
			s.logger.Info("security: scan complete", "scan", args.ScanID)
		}
	}
	return nil
}
