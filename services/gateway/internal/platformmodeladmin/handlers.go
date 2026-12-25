// handlers.go — the platform-wide model-admin role (ADR-0150): who may
// mutate the LLM catalogue (retire/un-retire/set-replacement), and
// self-service grant/revoke once bootstrapped. Gated on itself — only a
// current platform model admin can view or change the list.
package platformmodeladmin

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// Deps holds exactly the dependencies the platform-model-admin handlers
// need.
type Deps struct {
	Admins Store
	Audit  AuditStore
	Logger *slog.Logger
}

// RequireAdmin gates a request on the caller holding the platform-wide
// model-admin role (ADR-0150) — replaces integration:manage on the LLM
// catalogue mutation endpoints, since retiring/replacing a model is a
// platform-wide action no single collective's admin role should imply.
// Called from this package's own handlers AND from llm_config.go's
// catalogue-mutation handlers (a different domain).
func (d *Deps) RequireAdmin(w http.ResponseWriter, r *http.Request, reason string) bool {
	if d.Admins == nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "platform admin store unavailable"})
		return false
	}
	ok, err := d.Admins.IsPlatformModelAdmin(r.Context(), authctx.CollectiveSlug(r.Context()), authctx.PartnerID(r.Context()))
	if err != nil {
		d.Logger.Error("platform model admin check failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
		return false
	}
	if !ok {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": reason})
		return false
	}
	return true
}

// AuditAction records one platform-model audit entry. actor is resolved
// from the caller's JWT username (the same identity the platform-model-admin
// gate keys on). before/after are marshalled to JSONB; a nil marshals to an
// empty object. A nil audit store (unconfigured) is a silent no-op.
//
// Best-effort by design: the mutation it audits has already committed by the
// time this runs, so a failed audit write is logged at Error (an operator can
// alarm on it) but never rolls back or fails the request.
func (d *Deps) AuditAction(ctx context.Context, action, target string, before, after any) {
	if d.Audit == nil {
		return
	}
	e := AuditEntry{
		Actor:  authctx.Username(ctx),
		Action: action,
		Target: target,
		Before: auditJSON(before),
		After:  auditJSON(after),
	}
	if err := d.Audit.RecordPlatformModelAudit(ctx, e); err != nil {
		// Never block the (already-applied) mutation on an audit hiccup — log
		// loudly so it can be alarmed on, then carry on.
		d.Logger.Error("platform model audit write failed", "err", err, "action", action, "target", target)
	}
}

// auditJSON marshals a before/after snapshot to JSON, degrading to an empty
// object on nil or a marshal error (an audit row must never be lost to a
// snapshot-encoding problem).
func auditJSON(v any) json.RawMessage {
	if v == nil {
		return json.RawMessage(`{}`)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}

// HandleListPlatformModelAdmins returns every current grant. Gated on itself
// — a caller who isn't a platform model admin gets 403, which the web layer
// reads as "not an admin" rather than fetching the list separately.
//
//	@Summary      List platform model admins
//	@Tags         metering
//	@Produce      json
//	@Security     BearerAuth
//	@Success      200  {object}  map[string]interface{}
//	@Failure      403  {object}  map[string]string
//	@Router       /v1/platform/model-admins [get]
func (d *Deps) HandleListPlatformModelAdmins(w http.ResponseWriter, r *http.Request) {
	if !d.RequireAdmin(w, r, "missing permission: platform model admin") {
		return
	}
	admins, err := d.Admins.ListPlatformModelAdmins(r.Context())
	if err != nil {
		d.Logger.Error("list platform model admins failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "list failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]any{"admins": admins})
}

// HandleGrantPlatformModelAdmin adds a new platform model admin. The body
// names a partner by username within one collective: "collective" (a slug), or
// the caller's own when it is left out. Idempotent.
func (d *Deps) HandleGrantPlatformModelAdmin(w http.ResponseWriter, r *http.Request) {
	if !d.RequireAdmin(w, r, "missing permission: platform model admin") {
		return
	}
	var req struct {
		Username   string `json:"username"`
		Collective string `json:"collective"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid JSON body"})
		return
	}
	username := strings.TrimSpace(req.Username)
	if username == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "username is required"})
		return
	}
	collective := strings.TrimSpace(req.Collective)
	if collective == "" {
		collective = authctx.CollectiveSlug(r.Context())
	}
	account, found, err := d.Admins.FindAccount(r.Context(), collective, username)
	if err != nil {
		d.Logger.Error("grant platform model admin: account lookup failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "grant failed"})
		return
	}
	if !found {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "no such partner in that collective"})
		return
	}
	if err := d.Admins.GrantPlatformModelAdmin(r.Context(), account.CollectiveID, account.PartnerID, authctx.Username(r.Context())); err != nil {
		d.Logger.Error("grant platform model admin failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "grant failed"})
		return
	}
	// Audit (ADR-0164): who granted the role to whom.
	d.AuditAction(r.Context(), "grant_admin", username, nil, map[string]any{
		"admin": true, "granted_by": authctx.Username(r.Context()),
		"collective_id": account.CollectiveID, "partner_id": account.PartnerID,
	})
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// HandleRevokePlatformModelAdmin removes a platform model admin. Refuses to
// revoke the last active admin (deactivated holders do not count) — that would
// permanently lock everyone out of the role with no in-app recovery (mirrors the bootstrap-is-out-of-band
// asymmetry: getting back in would again require raw SQL).
func (d *Deps) HandleRevokePlatformModelAdmin(w http.ResponseWriter, r *http.Request) {
	if !d.RequireAdmin(w, r, "missing permission: platform model admin") {
		return
	}
	collectiveID := strings.TrimSpace(r.PathValue("collective_id"))
	partnerID := strings.TrimSpace(r.PathValue("partner_id"))
	if collectiveID == "" || partnerID == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "collective and partner id are required"})
		return
	}
	admins, err := d.Admins.ListPlatformModelAdmins(r.Context())
	if err != nil {
		d.Logger.Error("revoke platform model admin: list failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "list failed"})
		return
	}
	target := partnerID // the audit names the account by username when it can
	for _, admin := range admins {
		if admin.CollectiveID == collectiveID && admin.PartnerID == partnerID {
			target = admin.Username
		}
	}
	if err := d.Admins.RevokePlatformModelAdmin(r.Context(), collectiveID, partnerID); err != nil {
		if errors.Is(err, ErrLastActiveAdmin) {
			httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "cannot revoke the last platform model admin"})
			return
		}
		d.Logger.Error("revoke platform model admin failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "revoke failed"})
		return
	}
	// Audit (ADR-0164): who revoked the role from whom — the exact record
	// ADR-0150 flagged as missing ("a revoke leaves no record of who did it").
	d.AuditAction(r.Context(), "revoke_admin", target,
		map[string]any{"admin": true, "collective_id": collectiveID, "partner_id": partnerID},
		map[string]any{"admin": false})
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
