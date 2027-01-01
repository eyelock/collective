// Gold grade — continuous regression + drift alerting (ADR-0146, S7). Gold is
// Silver's exact run engine (runSilver, skill_silver_worker.go) invoked as
// kind="gold" from a scheduled sweep instead of an HTTP click, against an
// explicit, Partner-chosen SET of target models rather than the default
// resolution chain. This file owns enrollment/target management, the pure
// content-hash-gate and regression logic, and the HTTP handlers; the
// scheduled sweep + per-target run lives in skill_gold_worker.go; the SQL
// lives in skill_gold_store.go.
package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// ---------------------------------------------------------------------------
// Types.
// ---------------------------------------------------------------------------

// goldTargetInput is one requested target model on enroll/add.
type goldTargetInput struct {
	Vendor string `json:"vendor"`
	Model  string `json:"model"`
}

// goldEnrollRequest is the POST /gold/enroll body — at least one target
// required (ADR-0146 §1/§3: Gold never inherits a silent default).
type goldEnrollRequest struct {
	Targets       []goldTargetInput `json:"targets"`
	CadenceDays   int               `json:"cadence_days"`
	SpendCapCents int               `json:"spend_cap_cents"`
}

// goldPatchRequest is the PATCH /gold/enroll body — every field optional.
type goldPatchRequest struct {
	Paused        *bool `json:"paused"`
	CadenceDays   *int  `json:"cadence_days"`
	SpendCapCents *int  `json:"spend_cap_cents"`
}

// goldEnrollment is the skill-level Gold settings row.
type goldEnrollment struct {
	SkillID       string `json:"skill_id"`
	EnrolledBy    string `json:"enrolled_by"`
	CadenceDays   int    `json:"cadence_days"`
	SpendCapCents int    `json:"spend_cap_cents"`
	Paused        bool   `json:"paused"`
	EnrolledAt    string `json:"enrolled_at"`
}

// goldTarget is one watched model, with its own schedule + last-check state.
type goldTarget struct {
	ID           string  `json:"id"`
	Vendor       string  `json:"vendor"`
	Model        string  `json:"model"`
	NextCheckAt  string  `json:"next_check_at"`
	LastStatus   string  `json:"last_status,omitempty"`
	LastPassRate float64 `json:"last_pass_rate,omitempty"`
	Regressed    bool    `json:"regressed,omitempty"`
}

// goldStatus is the GET /v1/skills/{id}/gold response.
type goldStatus struct {
	Enrollment *goldEnrollment `json:"enrollment,omitempty"`
	Targets    []goldTarget    `json:"targets,omitempty"`
	// CanRaise reports whether the caller may raise what the enrollment spends.
	CanRaise bool `json:"can_raise"`
}

// dueTarget is one (skill, target) pair the sweep found due for a check.
type dueTarget struct {
	TargetID      string
	SkillID       string
	SkillName     string
	CollectiveID  string
	EnrolledBy    string
	Vendor        string
	Model         string
	CadenceDays   int
	SpendCapCents int
	LastHash      string
}

// goldStore is the persistence seam for Gold enrollment/targets + the
// regression baseline lookup. SQL impl in skill_gold_store.go is E2E-covered
// (ADR-0036), excluded from unit diff-coverage; the orchestration above it is
// faked in tests.
type goldStore interface {
	GetEnrollment(ctx context.Context, skillID, collectiveID string) (goldEnrollment, []goldTarget, bool, error)
	// Enroll creates the enrollment row + its initial targets in one
	// transaction. It returns errGoldNotEnroller, changing nothing, when another
	// member holds the enrollment.
	Enroll(ctx context.Context, skillID, collectiveID, enrolledBy string, cadenceDays, spendCapCents int, targets []goldTargetInput) error
	// PatchEnrollment applies the patch if raiser is the enrolling member, or if
	// the patch only reduces or stops the spend. Otherwise it returns
	// errGoldNotEnroller. An empty raiser may only reduce or stop.
	PatchEnrollment(ctx context.Context, skillID, collectiveID string, patch goldPatchRequest, raiser string) error
	Unenroll(ctx context.Context, skillID, collectiveID string) error
	// AddTarget adds a model to the enrollment that enroller holds.
	AddTarget(ctx context.Context, skillID, collectiveID, vendor, model, enroller string) (string, error)
	// HasPermission answers for a member with no request in progress, as the
	// registry's permission check does. A deactivated member holds nothing.
	HasPermission(ctx context.Context, collectiveID, partnerID, permission, scopeType, scopeID string) (bool, error)
	RemoveTarget(ctx context.Context, skillID, collectiveID, targetID string) error
	// GetTarget fetches one target regardless of due-ness — the manual "Run
	// now" path forces a run outside the sweep's own schedule (ADR-0146 §9
	// follow-up: a Partner shouldn't have to wait for the hourly sweep, or
	// reach for curl, to prove a specific model right now).
	GetTarget(ctx context.Context, skillID, collectiveID, targetID string) (dueTarget, bool, error)
	// ModelExists reports whether (vendor, model) is an enabled catalogue row
	// (ADR-0119) — enrollment must never pin an unresolvable model string.
	ModelExists(ctx context.Context, vendor, model string) (bool, error)
	// DueTargets returns every non-paused enrolled target with next_check_at
	// <= now — the sweep's per-hour worklist.
	DueTargets(ctx context.Context, now time.Time) ([]dueTarget, error)
	// SkillContentHash hashes the skill's current body + evals_json — the
	// change-detection gate (ADR-0146 §2). found=false if the skill is gone.
	SkillContentHash(ctx context.Context, skillID, collectiveID string) (hash string, found bool, err error)
	// MarkTargetSkipped advances next_check_at without a real run (unchanged
	// content) and records the free skill_evals row, stamped with the
	// (unchanged) hash the sweep just compared (ADR-0148 §1) so a stale-check
	// against this row is a no-op, matching reality.
	MarkTargetSkipped(ctx context.Context, targetID, skillID, collectiveID, vendor, model, hash string, cadenceDays int) error
	// MarkTargetRun updates a target's hash + schedule after its run
	// COMPLETES (not at enqueue time) — a crashed job leaves next_check_at
	// due, so the next sweep retries rather than silently marking it caught up.
	MarkTargetRun(ctx context.Context, targetID string, newHash string, cadenceDays int) error
	// RetryTargetLater moves a target's next check without stamping a hash.
	RetryTargetLater(ctx context.Context, targetID string, after time.Duration) error
	// GoldSpendCents sums this skill's trailing 30-day eval_kind='gold' spend
	// in cents (ADR-0146 §6 — the cap can't be enforced without skill_id/
	// eval_kind on llm_usage, see the ADR-0117/0118 amendment).
	GoldSpendCents(ctx context.Context, skillID string, since time.Time) (int, error)
	// PreviousGoldPassRate returns the most recent non-skipped kind='gold'
	// row's with-skill pass rate for this exact (skill,vendor,model), falling
	// back to the skill's last passing kind='silver' row (any model) for a
	// target's first real run (ADR-0146 §5).
	// currentRunID is left out: that run is already stored when this is read.
	// detail is that gold row's detail (empty for the silver fallback).
	PreviousGoldPassRate(ctx context.Context, skillID, vendor, model, currentRunID string) (rate float64, status, detail string, found bool, err error)
	// MarkRunRegressed stores a regressed marker on a run; GetEnrollment reads
	// the target's flag from its latest scored run.
	MarkRunRegressed(ctx context.Context, runID, marker string) error
	// HasPassingSilver reports whether the skill's live version has passed
	// Silver — enrollment's prerequisite (ADR-0146 §1, ADR-0186 §5).
	HasPassingSilver(ctx context.Context, skillID, collectiveID string) (bool, error)
	// NotifyPartner inserts one notifications row + fans it out to the
	// partner's delivery routes (ADR-0122), mirroring the registry's direct-
	// insert precedent — Gold's alert is a one-shot system event, not a
	// projection, so it doesn't need the notifier's interaction-driven path.
	NotifyPartner(ctx context.Context, collectiveID, partnerID, notificationType, preview string) error
}

// ---------------------------------------------------------------------------
// Who may raise the spend (ADR-0146 §6).
// ---------------------------------------------------------------------------

// errGoldNotEnroller is a change that only the enrolling member may make.
var errGoldNotEnroller = errors.New("only the enrolling member may raise the spend")

// goldNotEnrollerMessage is what a refused caller is told.
const goldNotEnrollerMessage = "Only the member who enrolled this skill in Gold, while they can edit it, can add a model, raise the cap, check more often or resume the checks. You can pause, lower the cap, check less often, remove a model or un-enroll."

func respondGoldRefused(w http.ResponseWriter) {
	httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"error": goldNotEnrollerMessage})
}

// goldReduceAccess admits a caller who may reduce or stop an enrollment: a
// member with write access to the skill, or the enrolling member, who keeps
// this even without it. canRaise is true only for the enrolling member with
// write access.
func (s *server) goldReduceAccess(w http.ResponseWriter, r *http.Request, skillID, collectiveID string) (enr goldEnrollment, found, canRaise, ok bool) {
	if _, err := uuid.Parse(skillID); err != nil {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"error": "skill not found in this collective"})
		return enr, false, false, false
	}
	enr, _, found, err := s.gold.GetEnrollment(r.Context(), skillID, collectiveID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not load Gold status"})
		return enr, false, false, false
	}
	callerID := authctx.PartnerID(r.Context())
	if !found || callerID == "" || enr.EnrolledBy != callerID {
		_, ok = s.requireSkillAccess(w, r, skillID, collectiveID, skillWriteAccess)
		return enr, found, false, ok
	}
	canRaise, err = s.memberCanWriteSkill(r.Context(), skillID, collectiveID, callerID)
	if err != nil {
		s.logger.Error("skill access check failed", "err", err, "skill", skillID)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "permission check failed"})
		return enr, found, false, false
	}
	return enr, found, canRaise, true
}

// memberCanWriteSkill applies the skill write rule to a named member, from the
// database, so that it also answers in the sweep, which has no caller.
func (s *server) memberCanWriteSkill(ctx context.Context, skillID, collectiveID, partnerID string) (bool, error) {
	workspaceID, _, _, _, _, found, err := s.routingCandidates.SkillRoutingState(ctx, skillID, collectiveID)
	if err != nil || !found {
		return false, err
	}
	return s.skillWritable(ctx, workspaceID, collectiveID, func(permission, scopeType, scopeID string) (bool, error) {
		return s.gold.HasPermission(ctx, collectiveID, partnerID, permission, scopeType, scopeID)
	})
}

// callerMayReadSkill reports whether the caller holds read access to the skill.
func (s *server) callerMayReadSkill(ctx context.Context, skillID, collectiveID string) (bool, error) {
	workspaceID, _, _, _, _, found, err := s.routingCandidates.SkillRoutingState(ctx, skillID, collectiveID)
	if err != nil || !found {
		return false, err
	}
	return s.hasSkillAccess(ctx, workspaceID, collectiveID, skillReadAccess)
}

// respondGoldStatus writes the enrollment as it now stands.
func (s *server) respondGoldStatus(w http.ResponseWriter, r *http.Request, code int, skillID, collectiveID string, canRaise bool) {
	enr, targets, found, err := s.gold.GetEnrollment(r.Context(), skillID, collectiveID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not load Gold status"})
		return
	}
	if !found {
		httpx.RespondJSON(w, code, goldStatus{})
		return
	}
	httpx.RespondJSON(w, code, goldStatus{Enrollment: &enr, Targets: targets, CanRaise: canRaise})
}

// ---------------------------------------------------------------------------
// Pure logic.
// ---------------------------------------------------------------------------

// defaultRegressionDelta is the platform constant for S7 (ADR-0146 §5) — not
// yet configurable; no signal it needs to be.
const defaultRegressionDelta = 0.15

// goldRegressed implements ADR-0146 §5's regression rule: a meaningful drop
// vs this target's own history, OR a flip from passing to not-passing.
func goldRegressed(previousPassRate, currentPassRate float64, previousStatus, currentStatus string) bool {
	if previousStatus == evals.StatusPassed && currentStatus != evals.StatusPassed {
		return true
	}
	return previousPassRate-currentPassRate >= defaultRegressionDelta
}

// goldRegressedPrefix starts the detail of a regressed Gold run (ADR-0146 §5).
// The rest of the marker is the result it regressed from, as <rate>:<status>.
const goldRegressedPrefix = "regressed:"

func goldRegressedMarker(baseRate float64, baseStatus string) string {
	return goldRegressedPrefix + strconv.FormatFloat(baseRate, 'g', -1, 64) + ":" + baseStatus
}

// parseGoldRegressedMarker reads a marker back. ok is false for any other detail.
func parseGoldRegressedMarker(detail string) (baseRate float64, baseStatus string, ok bool) {
	rest, ok := strings.CutPrefix(detail, goldRegressedPrefix)
	if !ok {
		return 0, "", false
	}
	rate, status, ok := strings.Cut(rest, ":")
	if !ok {
		return 0, "", false
	}
	baseRate, err := strconv.ParseFloat(rate, 64)
	if err != nil {
		return 0, "", false
	}
	return baseRate, status, true
}

// ---------------------------------------------------------------------------
// HTTP handlers.
// ---------------------------------------------------------------------------

// handleGoldEnroll enrolls a skill in Gold with one or more target models.
//
// POST /v1/skills/{id}/gold/enroll
func (s *server) handleGoldEnroll(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "no caller identity"})
		return
	}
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

	var req goldEnrollRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if len(req.Targets) == 0 {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "at least one target model is required — Gold never inherits a silent default"})
		return
	}
	for _, t := range req.Targets {
		if t.Vendor == "" || t.Model == "" {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "every target needs a vendor and a model"})
			return
		}
		exists, err := s.gold.ModelExists(r.Context(), t.Vendor, t.Model)
		if err != nil {
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not check the model catalogue"})
			return
		}
		if !exists {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": t.Vendor + "/" + t.Model + " isn't in the model catalogue"})
			return
		}
	}

	ok, err := s.gold.HasPassingSilver(r.Context(), skillID, collectiveID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not check Silver status"})
		return
	}
	if !ok {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "earn Silver on the live version first, then enroll this skill in Gold"})
		return
	}

	cadence := req.CadenceDays
	if cadence <= 0 {
		cadence = 7
	}
	cap := req.SpendCapCents
	if cap <= 0 {
		cap = 500
	}
	if err := s.gold.Enroll(r.Context(), skillID, collectiveID, callerID, cadence, cap, req.Targets); err != nil {
		if errors.Is(err, errGoldNotEnroller) {
			respondGoldRefused(w)
			return
		}
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not enroll"})
		return
	}
	s.respondGoldStatus(w, r, http.StatusCreated, skillID, collectiveID, true)
}

// handleGoldPatch updates cadence/cap/pause on an existing enrollment.
//
// PATCH /v1/skills/{id}/gold/enroll
func (s *server) handleGoldPatch(w http.ResponseWriter, r *http.Request) {
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	skillID := r.PathValue("id")
	_, found, canRaise, ok := s.goldReduceAccess(w, r, skillID, collectiveID)
	if !ok {
		return
	}
	var req goldPatchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	// The enrolling member may reduce or stop without read access, which does
	// not let them read the status. Checked before the change, so that a failed
	// check changes nothing.
	mayRead, err := s.callerMayReadSkill(r.Context(), skillID, collectiveID)
	if err != nil {
		s.logger.Error("skill access check failed", "err", err, "skill", skillID)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "permission check failed"})
		return
	}
	if found {
		raiser := ""
		if canRaise {
			raiser = authctx.PartnerID(r.Context())
		}
		if err := s.gold.PatchEnrollment(r.Context(), skillID, collectiveID, req, raiser); err != nil {
			if errors.Is(err, errGoldNotEnroller) {
				respondGoldRefused(w)
				return
			}
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not update enrollment"})
			return
		}
	}
	if !mayRead {
		httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "updated"})
		return
	}
	s.respondGoldStatus(w, r, http.StatusOK, skillID, collectiveID, canRaise)
}

// handleGoldUnenroll removes an enrollment entirely (targets cascade; eval
// history in skill_evals is untouched).
//
// DELETE /v1/skills/{id}/gold/enroll
func (s *server) handleGoldUnenroll(w http.ResponseWriter, r *http.Request) {
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	skillID := r.PathValue("id")
	if _, _, _, ok := s.goldReduceAccess(w, r, skillID, collectiveID); !ok {
		return
	}
	if err := s.gold.Unenroll(r.Context(), skillID, collectiveID); err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not un-enroll"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "unenrolled"})
}

// handleGoldAddTarget adds one model to an existing enrollment without
// touching cadence/cap (ADR-0146 §3).
//
// POST /v1/skills/{id}/gold/targets
func (s *server) handleGoldAddTarget(w http.ResponseWriter, r *http.Request) {
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	skillID := r.PathValue("id")
	if _, ok := s.requireSkillAccess(w, r, skillID, collectiveID, skillWriteAccess); !ok {
		return
	}
	var t goldTargetInput
	if err := json.NewDecoder(r.Body).Decode(&t); err != nil || t.Vendor == "" || t.Model == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": "vendor and model are required"})
		return
	}
	exists, err := s.gold.ModelExists(r.Context(), t.Vendor, t.Model)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not check the model catalogue"})
		return
	}
	if !exists {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": t.Vendor + "/" + t.Model + " isn't in the model catalogue"})
		return
	}
	enr, _, found, err := s.gold.GetEnrollment(r.Context(), skillID, collectiveID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not load Gold status"})
		return
	}
	callerID := authctx.PartnerID(r.Context())
	if found && enr.EnrolledBy != callerID {
		respondGoldRefused(w)
		return
	}
	id, err := s.gold.AddTarget(r.Context(), skillID, collectiveID, t.Vendor, t.Model, callerID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not add target"})
		return
	}
	httpx.RespondJSON(w, http.StatusCreated, map[string]string{"id": id})
}

// handleGoldRemoveTarget removes one target model. History for it stays in
// skill_evals (ADR-0146 §1).
//
// DELETE /v1/skills/{id}/gold/targets/{target_id}
func (s *server) handleGoldRemoveTarget(w http.ResponseWriter, r *http.Request) {
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	skillID := r.PathValue("id")
	if _, _, _, ok := s.goldReduceAccess(w, r, skillID, collectiveID); !ok {
		return
	}
	targetID := r.PathValue("target_id")
	if err := s.gold.RemoveTarget(r.Context(), skillID, collectiveID, targetID); err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not remove target"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "removed"})
}

// handleGoldStatus returns the enrollment + per-target rollup the Tests-tab
// Gold panel renders (ADR-0146 §9/§11).
//
// GET /v1/skills/{id}/gold
func (s *server) handleGoldStatus(w http.ResponseWriter, r *http.Request) {
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	skillID := r.PathValue("id")
	if _, ok := s.requireSkillAccess(w, r, skillID, collectiveID, skillReadAccess); !ok {
		return
	}
	enr, _, found, err := s.gold.GetEnrollment(r.Context(), skillID, collectiveID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not load Gold status"})
		return
	}
	canRaise := false
	if callerID := authctx.PartnerID(r.Context()); found && callerID != "" && enr.EnrolledBy == callerID {
		if canRaise, err = s.memberCanWriteSkill(r.Context(), skillID, collectiveID, callerID); err != nil {
			s.logger.Error("skill access check failed", "err", err, "skill", skillID)
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "permission check failed"})
			return
		}
	}
	s.respondGoldStatus(w, r, http.StatusOK, skillID, collectiveID, canRaise)
}

// handleGoldRunTargetNow forces one target to run right now, bypassing both
// the cadence due-check and the content-hash skip-gate — a manual click is
// itself the "something changed, or I just want proof" signal, so there is
// nothing to gate on except the spend cap, which still applies (a Partner's
// own click shouldn't be able to blow through their own budget guard). Normal
// partner auth (unlike the sweep-trigger endpoint, which is an ops/test tool
// behind a static token) — this is a first-class Partner action.
//
// POST /v1/skills/{id}/gold/targets/{target_id}/run
func (s *server) handleGoldRunTargetNow(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "no caller identity"})
		return
	}
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	skillID := r.PathValue("id")
	if _, ok := s.requireSkillAccess(w, r, skillID, collectiveID, skillWriteAccess); !ok {
		return
	}
	targetID := r.PathValue("target_id")

	t, ok, err := s.gold.GetTarget(r.Context(), skillID, collectiveID, targetID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not load target"})
		return
	}
	if !ok {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"error": "no such target"})
		return
	}

	hash, found, err := s.gold.SkillContentHash(r.Context(), skillID, collectiveID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not hash the skill"})
		return
	}
	if !found {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"error": "skill not found in this collective"})
		return
	}

	spent, err := s.gold.GoldSpendCents(r.Context(), skillID, time.Now().Add(-goldSpendCapWindow))
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not check the spend cap"})
		return
	}
	if spent >= t.SpendCapCents {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"error": "this month's Gold spend cap is already reached for this skill"})
		return
	}

	// Whoever starts a check by hand is its runner: the collective's payer
	// setting applies to it as to a Bronze or Silver run (ADR-0156 §4).
	payer, err := s.evalPayer(r.Context(), collectiveID)
	if err != nil {
		s.logger.Error("eval settings read failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not check who pays for this run"})
		return
	}
	harness := silverHarness(callerID, t.Vendor, t.Model)
	resolved := s.resolveLLM(r.Context(), harness, collectiveID, evalKeyHolder(payer, callerID), "")
	if why := s.evalKeyRefusal(resolved, payer); why != "" {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"error": why})
		return
	}
	var sent struct {
		EstimateCode string `json:"estimate_code"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&sent)
	}
	sk, ok := s.evalLoader.loadSkillVersion(r.Context(), skillID, collectiveID, "")
	if !ok {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not load the skill"})
		return
	}
	doc, why := runnableSuite(sk.Evals)
	if why != "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": why})
		return
	}
	if s.refuseStaleEstimate(w, r, sent.EstimateCode, skillEstimateInput{
		tier: tierGold, skill: sk, collectiveID: collectiveID,
		collectiveSlug: authctx.CollectiveSlug(r.Context()), doc: doc, payer: payer, resolved: resolved,
	}) {
		return
	}

	runID, err := s.enqueueGoldRun(r.Context(), t, hash, callerID, payer)
	if err != nil {
		s.logger.Error("gold: manual run enqueue failed", "target", targetID, "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not start the run"})
		return
	}
	httpx.RespondJSON(w, http.StatusAccepted, map[string]string{"run_id": runID, "status": "queued"})
}

// handleGoldSweepNow runs the hourly Gold sweep synchronously, on demand —
// token-gated and disabled (404) unless GOLD_SWEEP_TOKEN is set, same pattern
// as releaseAnnounceToken/versionProbeToken. Lets e2e (and ops, via a runbook
// curl) force a tick instead of waiting for River's PeriodicJob, since a real
// test can't sit through an hourly cadence.
//
// POST /v1/internal/gold-sweep
func (s *server) handleGoldSweepNow(w http.ResponseWriter, r *http.Request) {
	if s.goldSweepToken == "" {
		http.NotFound(w, r)
		return
	}
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(got), []byte(s.goldSweepToken)) != 1 {
		http.NotFound(w, r)
		return
	}
	if err := s.runGoldSweep(r.Context()); err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "sweep failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "swept"})
}
