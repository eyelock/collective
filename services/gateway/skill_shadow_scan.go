// Shadow re-scan dispatch — slice 3 of S8b (ADR-0181). Registry stages a
// drifted import's candidate content (fetch + static gate, its own domain);
// this file is gateway's half of the DB-mediated handoff: find what registry
// staged, scan it via the existing shield fan-out (ADR-0145, unmodified
// adapters), and let FinalizeScan (skill_security_store.go) write the verdict
// back to skill_external_imports instead of promoting/rejecting a live skill.
//
// No fetch capability lives here — gateway never talks to an upstream git
// host. It only ever reads candidate content already staged in Postgres.
package main

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/riverqueue/river"

	"github.com/eyelock/collective/libs/httpx"
)

// shadowCandidateLoader loads + decrypts one staged candidate — the shadow
// scan's equivalent of evalSkillLoader, reading skill_external_imports'
// candidate_* columns instead of the live skills row. Postgres-backed
// implementation (pgxShadowCandidateLoader) lives in
// skill_shadow_scan_store.go (ADR-0036 seam: SQL covered by E2E).
type shadowCandidateLoader interface {
	loadStagedCandidate(ctx context.Context, skillID string) (evalSkillData, bool)
}

// stagedCandidateRow is one skill_external_imports row with a candidate ready
// to dispatch (candidate_state = 'staged').
type stagedCandidateRow struct {
	SkillID      string
	CollectiveID string
	DriftCommit  string
	// ContentHash is the candidate's plaintext identity (libs/skills.ContentHash),
	// computed by the store, which holds the key to decrypt it.
	ContentHash string
}

// shadowDispatchStore is the dispatch job's storage seam.
type shadowDispatchStore interface {
	// ListStagedCandidates returns candidates awaiting dispatch, up to limit.
	ListStagedCandidates(ctx context.Context, limit int) ([]stagedCandidateRow, error)
	// MarkCandidateScanning records the newly-inserted shadow scan's id against
	// the import row and flips candidate_state to 'scanning' — guarded so a
	// candidate that decayed (drift_commit moved) between listing and this
	// write is not claimed.
	MarkCandidateScanning(ctx context.Context, skillID, scanID string) (claimed bool, err error)
	// PruneSuperseded deletes is_shadow scan rows (and their cascaded results)
	// that no skill_external_imports.shadow_scan_id references, older than
	// olderThan — the janitor half of decay (ADR-0181 §Slice 3 retention).
	PruneSuperseded(ctx context.Context, olderThan time.Duration) (deleted int, err error)
}

func shadowScanDispatchInterval() time.Duration {
	if v := getenv("SHADOW_SCAN_DISPATCH_INTERVAL_SECONDS", ""); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return time.Duration(n) * time.Second
		}
	}
	return 60 * time.Second
}

func shadowScanRetention() time.Duration {
	days := 90
	if v := getenv("SHADOW_SCAN_RETENTION_DAYS", ""); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			days = n
		}
	}
	return time.Duration(days) * 24 * time.Hour
}

// ShadowScanDispatchArgs is the River periodic job payload — empty, the
// dispatch re-reads due state from the DB every tick (Gold-sweep shape).
type ShadowScanDispatchArgs struct{}

// Kind is River's job-type discriminator.
func (ShadowScanDispatchArgs) Kind() string { return "shadow_scan_dispatch" }

// ShadowScanDispatchWorker drives the dispatch tick.
type ShadowScanDispatchWorker struct {
	river.WorkerDefaults[ShadowScanDispatchArgs]
	srv *server
}

func (w *ShadowScanDispatchWorker) Work(ctx context.Context, job *river.Job[ShadowScanDispatchArgs]) error {
	return w.srv.runShadowScanDispatch(ctx)
}

// runShadowScanDispatch enqueues a shadow scan for every staged candidate,
// then prunes superseded shadow scans (the same tick doubles as janitor —
// both are cheap local-DB operations, no reason for a second scheduled job).
func (s *server) runShadowScanDispatch(ctx context.Context) error {
	adapters := s.securityAdapters()
	if len(adapters) == 0 {
		// No scanners configured — nothing this dispatch can do; leave
		// candidates staged for the next tick rather than erroring the job.
		return nil
	}
	names := make([]string, 0, len(adapters))
	for _, a := range adapters {
		names = append(names, a.Name())
	}

	candidates, err := s.shadowDispatch.ListStagedCandidates(ctx, 50)
	if err != nil {
		s.logger.Error("shadow dispatch: list staged failed", "err", err)
	}
	for _, c := range candidates {
		scanID, err := s.securityScans.InsertShadowScan(ctx, c.SkillID, c.CollectiveID, c.DriftCommit, c.ContentHash, names)
		if err != nil {
			s.logger.Error("shadow dispatch: insert scan failed", "skill", c.SkillID, "err", err)
			continue
		}
		claimed, err := s.shadowDispatch.MarkCandidateScanning(ctx, c.SkillID, scanID)
		if err != nil {
			s.logger.Error("shadow dispatch: mark scanning failed", "skill", c.SkillID, "err", err)
			continue
		}
		if !claimed {
			// Decayed between listing and claiming (upstream moved again,
			// re-staging in progress) — this scan would attach to a superseded
			// candidate. Leave it; FinalizeScan's compare-and-set will find no
			// matching shadow_scan_id and write nothing, and pruning cleans it
			// up later. Don't enqueue adapter work for a scan nobody will read.
			continue
		}
		for _, a := range adapters {
			if err := s.securityJobs.enqueueSecurityScan(ctx, SecurityScanArgs{
				ScanID: scanID, SkillID: c.SkillID, CollectiveID: c.CollectiveID, Adapter: a.Name(), IsShadow: true,
			}); err != nil {
				s.logger.Error("shadow dispatch: enqueue failed", "scan", scanID, "adapter", a.Name(), "err", err)
				_ = s.securityScans.CompleteResult(ctx, scanID, a.Name(), AdapterResult{Status: "error", ErrMessage: "could not queue"})
			}
		}
	}

	if deleted, err := s.shadowDispatch.PruneSuperseded(ctx, shadowScanRetention()); err != nil {
		s.logger.Error("shadow dispatch: prune failed", "err", err)
	} else if deleted > 0 {
		s.logger.Info("shadow dispatch: pruned superseded scans", "count", deleted)
	}
	return nil
}

// handleShadowScanDispatchNow runs one dispatch tick synchronously on demand
// — token-gated and disabled (404) unless SHADOW_SCAN_DISPATCH_TOKEN is set,
// the exact same pattern as handleGoldSweepNow (ADR-0149): lets e2e force a
// tick instead of waiting on the PeriodicJob's cadence, which a deterministic
// test can't sit through.
//
// POST /v1/internal/shadow-scan-dispatch
func (s *server) handleShadowScanDispatchNow(w http.ResponseWriter, r *http.Request) {
	if s.shadowScanDispatchToken == "" {
		http.NotFound(w, r)
		return
	}
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(got), []byte(s.shadowScanDispatchToken)) != 1 {
		http.NotFound(w, r)
		return
	}
	if err := s.runShadowScanDispatch(r.Context()); err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "dispatch failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "dispatched"})
}
