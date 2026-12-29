// Package memberoffboard implements the member offboarding gateway handlers
// (ADR-0142; extracted ADR-0176).
//
//	POST   /v1/admin/members/{partner_id}/deactivate  — KC disable + registry stamp
//	POST   /v1/admin/members/{partner_id}/reactivate  — KC enable  + registry clear
//	DELETE /v1/admin/members/{partner_id}             — KC delete  + registry purge
//
// All three are JWT-authenticated (authn.Middleware) and collective:admin gated.
// The gateway is the identity boundary (ADR-0121), so KC changes happen here
// before the registry internal call updates the DB.
package memberoffboard

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/libs/offboard"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/collective"
	"github.com/eyelock/collective/services/gateway/internal/perms"
)

// IdentityProvider is the slice of the gateway's identityProvider interface
// (identity_provider.go) this domain needs — declared locally per ADR-0176's
// duck-typing rule, since identityProvider itself isn't extracted (it's also
// used by the invitations domain, with a different method subset). Satisfied
// structurally by *kcClient with no change on its side.
type IdentityProvider interface {
	DisableUser(ctx context.Context, realm, userID string) error
	EnableUser(ctx context.Context, realm, userID string) error
	DeleteUser(ctx context.Context, realm, userID string) error
}

// Offboarder stamps/clears deactivated_at or hard-deletes a partner row via
// the registry's internal endpoints (ADR-0142). Declared locally — it's only
// ever consumed by this domain, so there's no shared-seam case for a
// separate package the way perms.Checker had.
type Offboarder interface {
	DeactivateMemberDB(ctx context.Context, collectiveID, actorID, partnerID, reasonCategory, reasonNote string) (int, error)
	ReactivateMemberDB(ctx context.Context, collectiveID, actorID, partnerID string) (int, error)
	PurgeMemberDB(ctx context.Context, collectiveID, actorID, partnerID string) (int, error)
}

// Deps holds exactly the dependencies the offboard handlers need.
type Deps struct {
	KC          IdentityProvider
	Offboarder  Offboarder
	Perms       perms.Checker
	Collectives collective.Resolver
	Logger      *slog.Logger
}

type deactivateRequest struct {
	ReasonCategory string `json:"reason_category"`
	ReasonNote     string `json:"reason_note"`
}

// HandleDeactivateMember disables the member's Keycloak account then stamps
// deactivated_at in the registry. An unknown reason is refused before either. When the registry answers that it did not
// deactivate, the login is given back. With no answer the outcome is unknown,
// so the login stays disabled and the caller is told. Both sides are
// idempotent; a retry is safe.
func (d *Deps) HandleDeactivateMember(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, slug, targetID, ok := d.gate(w, r)
	if !ok {
		return
	}
	if targetID == callerID {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "cannot deactivate yourself"})
		return
	}

	var req deactivateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ReasonCategory == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "reason_category required"})
		return
	}
	if !offboard.ValidDeactivationReason(req.ReasonCategory) {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{
			"status":  "error",
			"reason":  "unknown_reason_category",
			"message": offboard.UnknownDeactivationReasonMessage(),
		})
		return
	}

	if err := d.KC.DisableUser(r.Context(), slug, targetID); err != nil {
		d.Logger.Error("keycloak disable user failed", "err", err, "partner", targetID)
		httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "keycloak disable failed"})
		return
	}

	status, err := d.Offboarder.DeactivateMemberDB(r.Context(), collectiveID, callerID, targetID, req.ReasonCategory, req.ReasonNote)
	// 502, 503 and 504 are a proxy or an unready service in the way: like a
	// transport error, they do not say whether the registry made the change.
	// Giving the login back then could let a deactivated member sign in.
	if err != nil || status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout {
		d.Logger.Error("registry deactivate unconfirmed", "err", err, "status", status, "partner", targetID)
		httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{
			"status":  "error",
			"reason":  "deactivate_unconfirmed",
			"message": "Could not confirm the deactivation. Their login is disabled. Try again.",
		})
		return
	}
	switch status {
	case http.StatusOK:
		httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	case http.StatusConflict:
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "error", "reason": "already_deactivated"})
	default:
		d.undoDisable(w, r, slug, targetID, status)
	}
}

// undoDisable gives the login back after the registry refused or failed a
// deactivation, then reports why. If the login cannot be given back the caller
// must hear of it: a retry repeats both calls.
func (d *Deps) undoDisable(w http.ResponseWriter, r *http.Request, slug, targetID string, status int) {
	lastAdmin := status == http.StatusUnprocessableEntity
	if !lastAdmin {
		d.Logger.Error("registry deactivate failed", "status", status, "partner", targetID)
	}
	if err := d.KC.EnableUser(r.Context(), slug, targetID); err != nil {
		d.Logger.Error("keycloak re-enable failed after deactivate was not made", "err", err, "partner", targetID)
		reason := "deactivate_failed_login_disabled"
		message := "Not deactivated: the change failed. Their login is still disabled. Try again."
		if lastAdmin {
			reason = "login_still_disabled"
			message = "Not deactivated: this is the only active platform model admin. Their login is still disabled. Try again."
		}
		httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": reason, "message": message})
		return
	}
	if lastAdmin {
		respondLastPlatformAdmin(w)
		return
	}
	httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "deactivate failed"})
}

// HandleReactivateMember re-enables the member's Keycloak account and clears
// deactivated_at in the registry.
func (d *Deps) HandleReactivateMember(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, slug, targetID, ok := d.gate(w, r)
	if !ok {
		return
	}
	if samePartner(targetID, callerID) {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "cannot reactivate yourself"})
		return
	}

	if err := d.KC.EnableUser(r.Context(), slug, targetID); err != nil {
		d.Logger.Error("keycloak enable user failed", "err", err, "partner", targetID)
		httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "keycloak enable failed"})
		return
	}

	status, err := d.Offboarder.ReactivateMemberDB(r.Context(), collectiveID, callerID, targetID)
	if err != nil {
		d.Logger.Error("registry reactivate failed", "err", err, "partner", targetID)
		httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "registry unreachable"})
		return
	}
	if status == http.StatusConflict {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "error", "reason": "not_deactivated"})
		return
	}
	if status != http.StatusOK {
		httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "reactivate failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// HandlePurgeMember hard-deletes the member from the registry (history-gated)
// and deletes the Keycloak user.
func (d *Deps) HandlePurgeMember(w http.ResponseWriter, r *http.Request) {
	callerID, collectiveID, slug, targetID, ok := d.gate(w, r)
	if !ok {
		return
	}
	if targetID == callerID {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "cannot purge yourself"})
		return
	}

	// Registry pre-checks history and returns 409 if any exists — do this
	// before touching Keycloak so we don't delete a login for a blocked purge.
	status, err := d.Offboarder.PurgeMemberDB(r.Context(), collectiveID, callerID, targetID)
	if err != nil {
		d.Logger.Error("registry purge failed", "err", err, "partner", targetID)
		httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "registry unreachable"})
		return
	}
	if status == http.StatusUnprocessableEntity {
		respondLastPlatformAdmin(w)
		return
	}
	if status == http.StatusConflict {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "error", "reason": "history_exists"})
		return
	}
	if status != http.StatusOK {
		httpx.RespondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "purge failed"})
		return
	}

	if err := d.KC.DeleteUser(r.Context(), slug, targetID); err != nil {
		d.Logger.Error("keycloak delete user failed after registry purge", "err", err, "partner", targetID)
		// Registry row is already gone; log but don't fail the caller.
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// respondLastPlatformAdmin reports a refusal to take the only active platform
// model admin out of use (ADR-0150).
func respondLastPlatformAdmin(w http.ResponseWriter) {
	httpx.RespondJSON(w, http.StatusUnprocessableEntity, map[string]string{"status": "denied", "reason": "last_platform_admin"})
}

// samePartner compares two partner ids as UUIDs, so another spelling of the
// same id (upper case, no hyphens) still matches.
func samePartner(a, b string) bool {
	x, errA := uuid.Parse(a)
	y, errB := uuid.Parse(b)
	if errA != nil || errB != nil {
		return a == b
	}
	return x == y
}

// gate resolves caller + collective + target and enforces collective:admin.
// Returns (callerID, collectiveUUID, collectiveSlug, targetPartnerID, ok);
// writes 4xx and returns ok=false on any failure.
func (d *Deps) gate(w http.ResponseWriter, r *http.Request) (callerID, collectiveID, slug, targetID string, ok bool) {
	callerID = authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusUnauthorized, map[string]string{"status": "error", "reason": "unauthorized"})
		return
	}
	collectiveID = collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	slug = authctx.CollectiveSlug(r.Context())
	targetID = r.PathValue("partner_id")
	if targetID == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "partner_id required"})
		return
	}
	allowed, err := d.Perms.HasPermission(r.Context(), slug, callerID, "collective:admin", "collective", collectiveID)
	if err != nil || !allowed {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "collective admin required"})
		return
	}
	ok = true
	return
}
