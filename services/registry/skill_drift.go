// Upstream drift detection for external skill imports — slice 2 of S8b
// (ADR-0181). A plain ticker (not River — registry has no River client, and
// this ADR keeps it that way) walks active imports whose recorded source_ref
// is re-resolvable (branches/tags — never a pinned 40-hex SHA, which cannot
// drift by construction), asks each upstream for the ref's current hash via
// a lightweight ls-refs (no clone), and records drift when it differs from
// resolved_commit. Detection only: nothing is fetched, applied, or scanned
// here — the shadow re-scan is slice 3, and applying an update is always the
// Partner's explicit reimport, never automatic.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/storage/memory"

	"github.com/eyelock/collective/libs/outbound"
)

// Sweep cadence and rate-limit knobs (ADR-0181 §Slice 2). The tick decides
// when to look for due work; the per-import floor decides how often any one
// import may actually be re-checked — two deliberately different numbers, so
// no global setting can make one import hammer its upstream host.
func driftSweepInterval() time.Duration {
	return envSeconds("DRIFT_SWEEP_INTERVAL_SECONDS", time.Hour)
}

func driftCheckMinInterval() time.Duration {
	return envSeconds("DRIFT_CHECK_MIN_INTERVAL_SECONDS", 6*time.Hour)
}

// driftManualCheckMinInterval is the on-demand endpoint's own, shorter floor —
// gating a manual click at the sweep's 6h floor would defeat the endpoint's
// purpose ("I just pushed a fix upstream, does Collective see it").
func driftManualCheckMinInterval() time.Duration {
	return envSeconds("DRIFT_MANUAL_CHECK_MIN_INTERVAL_SECONDS", 15*time.Minute)
}

func driftSweepMaxChecks() int {
	if v := getenv("DRIFT_SWEEP_MAX_CHECKS_PER_TICK", ""); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return 50
}

func envSeconds(key string, def time.Duration) time.Duration {
	if v := getenv(key, ""); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return time.Duration(n) * time.Second
		}
	}
	return def
}

// driftCheckTimeout bounds one upstream ls-refs call so a single slow or
// unreachable host cannot stall the rest of a tick's batch.
const driftCheckTimeout = 15 * time.Second

// refLister is the seam between the sweep and the network: one ls-refs
// against a remote, returning every advertised ref name → hash. The fake in
// tests implements this; production uses gogitRefLister.
type refLister interface {
	ListRefs(ctx context.Context, url string) (map[string]string, error)
}

// gogitRefLister asks the remote for its advertised refs over the git wire
// protocol — the ls-refs equivalent, no clone, no object transfer. Same
// any-git-host posture as ADR-0152 §1's fetch.
type gogitRefLister struct{}

func (gogitRefLister) ListRefs(ctx context.Context, url string) (map[string]string, error) {
	if err := outbound.CheckURL(url); err != nil {
		return nil, err
	}
	remote := git.NewRemote(memory.NewStorage(), &config.RemoteConfig{
		Name: "origin", URLs: []string{url},
	})
	refs, err := remote.ListContext(ctx, &git.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(refs))
	symbolic := map[string]string{}
	for _, ref := range refs {
		if ref.Type() == plumbing.SymbolicReference {
			symbolic[ref.Name().String()] = ref.Target().String()
			continue
		}
		out[ref.Name().String()] = ref.Hash().String()
	}
	// Resolve HEAD through its symbolic target so callers can look up "HEAD"
	// directly when the import tracks the remote's default branch (ref "").
	if target, ok := symbolic["HEAD"]; ok {
		if hash, ok := out[target]; ok {
			out["HEAD"] = hash
		}
	}
	return out, nil
}

// resolveAdvertisedRef finds the commit hash the recorded source_ref
// currently points at among a remote's advertised refs. Ref "" means the
// remote's default branch (HEAD). For tags, the peeled entry (^{}) is
// preferred: an annotated tag's own hash is a tag object, not the commit the
// original clone resolved HEAD to — comparing the unpeeled hash against
// resolved_commit would report false drift on every annotated tag.
func resolveAdvertisedRef(refs map[string]string, sourceRef string) (string, bool) {
	if sourceRef == "" {
		hash, ok := refs["HEAD"]
		return hash, ok
	}
	if hash, ok := refs["refs/heads/"+sourceRef]; ok {
		return hash, true
	}
	if hash, ok := refs["refs/tags/"+sourceRef+"^{}"]; ok {
		return hash, true
	}
	if hash, ok := refs["refs/tags/"+sourceRef]; ok {
		return hash, true
	}
	return "", false
}

// driftDueRow is one import due for a check this tick — already filtered to
// import_status='active', non-SHA-pinned, and past the per-import floor by
// the store query. WorkspaceID/CollectiveID/SkillPath/CurrentDriftCommit are
// carried so a genuinely new drift observation can be staged (ADR-0181
// §Slice 3) without a second round-trip to look them up.
type driftDueRow struct {
	SkillID            string
	SourceURL          string
	SourceRef          string
	ResolvedCommit     string
	WorkspaceID        string
	CollectiveID       string
	SkillPath          string
	CurrentDriftCommit string
}

// driftStore is the sweep's storage seam, implemented by pgxPluginStore.
type driftStore interface {
	// ListDriftDueImports returns up to limit active, non-SHA-pinned imports
	// whose last_checked_at is NULL or older than floor, oldest-first — the
	// per-tick cap's overflow naturally rolls to the next tick.
	ListDriftDueImports(ctx context.Context, floor time.Duration, limit int) ([]driftDueRow, error)
	// RecordDriftCheck stamps last_checked_at=now and reconciles the drift
	// columns against the observed upstream hash: observed == resolved_commit
	// clears drift; a hash different from both resolved_commit and the
	// currently-recorded drift_commit overwrites drift_commit in place,
	// re-stamps drift_detected_at, and — the ADR-0181 §Slice 3 decay rule —
	// invalidates any staged/scanning/resolved candidate for the OLD drift in
	// the same statement. Returns isNewDrift=true exactly when that decay
	// fired, telling the caller a fresh candidate needs staging.
	RecordDriftCheck(ctx context.Context, skillID, observedHash string) (isNewDrift bool, err error)
	// TouchDriftCheck stamps last_checked_at only — used when the upstream
	// check itself failed, so an unreachable host is retried on the normal
	// floor cadence rather than hammered every tick.
	TouchDriftCheck(ctx context.Context, skillID string) error
}

// sweepDrift runs one tick: batch the due rows by (source_url, source_ref) so
// N imports of one popular repo cost its host one ls-refs call, resolve each
// group's ref once, and record per-row.
func sweepDrift(ctx context.Context, store driftStore, lister refLister, stager candidateStager, logger *slog.Logger) {
	due, err := store.ListDriftDueImports(ctx, driftCheckMinInterval(), driftSweepMaxChecks())
	if err != nil {
		logger.Error("drift sweep: list due imports failed", "err", err)
		return
	}
	if len(due) == 0 {
		return
	}

	type group struct{ rows []driftDueRow }
	groups := map[string]*group{}
	order := []string{}
	for _, row := range due {
		key := row.SourceURL + "\x00" + row.SourceRef
		g, ok := groups[key]
		if !ok {
			g = &group{}
			groups[key] = g
			order = append(order, key)
		}
		g.rows = append(g.rows, row)
	}

	for _, key := range order {
		g := groups[key]
		first := g.rows[0]
		checkCtx, cancel := context.WithTimeout(ctx, driftCheckTimeout)
		refs, err := lister.ListRefs(checkCtx, first.SourceURL)
		cancel()
		if err != nil {
			logger.Warn("drift sweep: upstream check failed", "source", first.SourceURL, "err", err)
			for _, row := range g.rows {
				if terr := store.TouchDriftCheck(ctx, row.SkillID); terr != nil {
					logger.Error("drift sweep: touch failed", "skill", row.SkillID, "err", terr)
				}
			}
			continue
		}
		observed, ok := resolveAdvertisedRef(refs, first.SourceRef)
		if !ok {
			// The recorded ref no longer exists upstream (deleted branch/tag) —
			// a real signal, but not one this slice surfaces yet; treat as a
			// failed check so the row retries on the normal cadence.
			logger.Warn("drift sweep: recorded ref no longer advertised", "source", first.SourceURL, "ref", first.SourceRef)
			for _, row := range g.rows {
				if terr := store.TouchDriftCheck(ctx, row.SkillID); terr != nil {
					logger.Error("drift sweep: touch failed", "skill", row.SkillID, "err", terr)
				}
			}
			continue
		}
		for _, row := range g.rows {
			isNew, rerr := store.RecordDriftCheck(ctx, row.SkillID, observed)
			if rerr != nil {
				logger.Error("drift sweep: record check failed", "skill", row.SkillID, "err", rerr)
				continue
			}
			if isNew {
				stageDriftCandidate(ctx, stager, row, observed, logger)
			}
		}
	}
}

// stageDriftCandidate fetches a newly-drifted commit's full content and
// stages it for the shadow scan dispatch (ADR-0181 §Slice 3) — the one place
// in this slice that does a real git fetch (ls-refs alone isn't enough once
// content, not just a hash, is needed). Best-effort: a fetch/stage failure is
// logged and left for the next sweep tick to retry naturally on the next
// drift observation — RecordDriftCheck already recorded the drift itself, so
// nothing is silently lost, only the staging is delayed.
func stageDriftCandidate(ctx context.Context, stager candidateStager, row driftDueRow, candidateCommit string, logger *slog.Logger) {
	if stager == nil {
		return
	}
	if err := stager.StageCandidate(ctx, row, candidateCommit); err != nil {
		logger.Error("drift sweep: stage candidate failed", "skill", row.SkillID, "commit", candidateCommit, "err", err)
	}
}

// runDriftSweepWorker drives the periodic sweep; terminates on ctx cancel.
// Same shape as runDeletionWorker — registry's existing background-loop
// precedent, not a new pattern.
func runDriftSweepWorker(ctx context.Context, store driftStore, lister refLister, stager candidateStager, logger *slog.Logger) {
	ticker := time.NewTicker(driftSweepInterval())
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweepDrift(ctx, store, lister, stager, logger)
		}
	}
}

// POST /v1/workspaces/{slug}/skills/{id}/check-update — the on-demand form of
// the same single-row check the sweep does, behind its own shorter floor.
// Inside the floor it returns the last-known state with checked_at, never
// re-fetching — a manual click is not a bypass of upstream-hammering limits.
func (s *server) handleCheckSkillUpdate(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	slug := r.PathValue("slug")
	skillID := r.PathValue("id")

	wsID, err := s.workspaces.ResolveWorkspace(r.Context(), cid, slug)
	if err != nil {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "error", "reason": "workspace not found"})
		return
	}
	if ok := s.requireWorkspaceSkillManage(w, r, cid, caller, "skill:write", wsID); !ok {
		return
	}

	if !s.requireSkillInWorkspace(w, r, skillID, wsID) {
		return
	}

	imp, ok, err := s.plugins.GetExternalImport(r.Context(), skillID)
	if err != nil {
		s.logger.Error("check-update: load provenance failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error"})
		return
	}
	if !ok {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "this skill was not imported from git — nothing to check"})
		return
	}

	// A SHA-pinned import cannot drift by construction — monitoring is opted
	// out, and the response says so instead of pretending to have checked.
	if isFullSHA(imp.SourceRef) {
		respondJSON(w, http.StatusOK, map[string]any{
			"status":    "pinned",
			"monitored": false,
			"reason":    "pinned @ " + shortSHA(imp.ResolvedCommit) + " — updates not monitored by design; re-import with a branch ref to enable monitoring",
		})
		return
	}

	// Inside the manual floor: answer from the last check, don't re-fetch.
	if imp.LastCheckedAt != nil && time.Since(*imp.LastCheckedAt) < driftManualCheckMinInterval() {
		respondJSON(w, http.StatusOK, driftStateResponse(imp, "cached"))
		return
	}

	checkCtx, cancel := context.WithTimeout(r.Context(), driftCheckTimeout)
	refs, err := s.driftLister.ListRefs(checkCtx, imp.SourceURL)
	cancel()
	if err != nil {
		_ = s.plugins.TouchDriftCheck(r.Context(), skillID)
		if isRefused(err) {
			respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": outbound.ErrRefused.Error()})
			return
		}
		respondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "upstream check failed: " + err.Error()})
		return
	}
	observed, found := resolveAdvertisedRef(refs, imp.SourceRef)
	if !found {
		_ = s.plugins.TouchDriftCheck(r.Context(), skillID)
		respondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "ref " + imp.SourceRef + " is no longer advertised by " + imp.SourceURL})
		return
	}
	isNew, err := s.plugins.RecordDriftCheck(r.Context(), skillID, observed)
	if err != nil {
		s.logger.Error("check-update: record check failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error"})
		return
	}
	if isNew && s.candidateStager != nil {
		wsID, wserr := s.plugins.GetPluginWorkspaceIDForSkill(r.Context(), skillID)
		if wserr != nil {
			s.logger.Error("check-update: load workspace for staging failed", "err", wserr)
		} else {
			row := driftDueRow{
				SkillID: skillID, SourceURL: imp.SourceURL, SourceRef: imp.SourceRef,
				ResolvedCommit: imp.ResolvedCommit, WorkspaceID: wsID, CollectiveID: cid, SkillPath: imp.SkillPath,
			}
			if serr := s.candidateStager.StageCandidate(r.Context(), row, observed); serr != nil {
				s.logger.Error("check-update: stage candidate failed", "err", serr)
			}
		}
	}

	fresh, _, err := s.plugins.GetExternalImport(r.Context(), skillID)
	if err != nil {
		s.logger.Error("check-update: reload provenance failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error"})
		return
	}
	respondJSON(w, http.StatusOK, driftStateResponse(fresh, "checked"))
}

// driftStateResponse is the shared shape of a check-update answer and the
// drift block on the skill detail view — one vocabulary for "is an update
// available", not two.
func driftStateResponse(imp externalImportRow, source string) map[string]any {
	resp := map[string]any{
		"status":           source,
		"monitored":        true,
		"update_available": imp.DriftCommit != "",
	}
	if imp.LastCheckedAt != nil {
		resp["last_checked_at"] = imp.LastCheckedAt.UTC().Format(time.RFC3339)
	}
	if imp.DriftCommit != "" {
		resp["drift_commit"] = imp.DriftCommit
		resp["drift_commit_short"] = shortSHA(imp.DriftCommit)
		if imp.DriftDetectedAt != nil {
			resp["drift_detected_at"] = imp.DriftDetectedAt.UTC().Format(time.RFC3339)
		}
	}
	return resp
}

// isPinnedRef is the display-side twin of the sweep's SHA exclusion — used by
// the detail view to label a pinned import's monitoring opt-out loudly.
func isPinnedRef(sourceRef string) bool {
	return isFullSHA(strings.TrimSpace(sourceRef))
}
