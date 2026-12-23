// authz.go — authorization for the Schedule domain (ADR-0162 §3).
//
// The anchor decides the gate, mirroring ticket_authz.go:
//
//	linked booking   → party to the source collaboration (review/consultancy/
//	                   discussion), via the central party resolver.
//	unlinked booking → identity: the booker or the bookee (ADR-0099).
//	availability     → identity only: the owning partner (owner-only writes) —
//	                   there is no anchor other than the partner it belongs to.
//
// The coarse permission slugs (schedule:read/book/manage) back an ADMIN
// OVERRIDE path only: acting on a partner's schedule you are neither the
// owner of nor a party to. Ordinary self-service (book your own request,
// manage your own availability, cancel your own booking) needs nothing
// beyond authentication — the same "standalone task" precedent
// ticket_authz.go documents for requireTicketCreate.
package schedule

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// Permission slugs checked at collective scope for the admin-override path.
const (
	permScheduleRead   = "schedule:read"
	permScheduleBook   = "schedule:book"
	permScheduleManage = "schedule:manage"
)

// authz memoises one request's anchor checks. Not safe for concurrent use —
// build one per request with newAuthz.
type authz struct {
	d            *Deps
	collectiveID string
	slug         string
	callerID     string
	perms        map[string]bool
	parties      map[string]bool
}

func (d *Deps) newAuthz(ctx context.Context, collectiveID, callerID string) *authz {
	return &authz{
		d:            d,
		collectiveID: collectiveID,
		slug:         authctx.CollectiveSlug(ctx),
		callerID:     callerID,
		perms:        map[string]bool{},
		parties:      map[string]bool{},
	}
}

// hasCollectivePerm asks the registry (memoised) for a collective-scoped
// permission — the admin-override layer, never the ordinary self-service path.
func (a *authz) hasCollectivePerm(ctx context.Context, permission string) (bool, error) {
	if got, ok := a.perms[permission]; ok {
		return got, nil
	}
	if a.d.Perms == nil || a.callerID == "" {
		return false, nil
	}
	got, err := a.d.Perms.HasPermission(ctx, a.slug, a.callerID, permission, "collective", a.collectiveID)
	if err != nil {
		return false, err
	}
	a.perms[permission] = got
	return got, nil
}

// isSourceParty asks the central resolver (memoised) for party membership.
func (a *authz) isSourceParty(ctx context.Context, kind, id string) (bool, error) {
	key := kind + "|" + id
	if got, ok := a.parties[key]; ok {
		return got, nil
	}
	if a.d.Parties == nil || a.callerID == "" {
		return false, nil
	}
	got, err := a.d.Parties.IsParty(ctx, a.collectiveID, kind, id, a.callerID)
	if err != nil {
		return false, err
	}
	a.parties[key] = got
	return got, nil
}

// canSeeBooking = booker ∪ bookee ∪ source party ∪ schedule:read override.
func (a *authz) canSeeBooking(ctx context.Context, b BookingSummary) (bool, error) {
	if a.callerID != "" && (a.callerID == b.BookerPartnerID || a.callerID == b.BookeePartnerID) {
		return true, nil
	}
	if b.SourceKind != "" && b.SourceID != "" {
		if ok, err := a.isSourceParty(ctx, b.SourceKind, b.SourceID); err != nil || ok {
			return ok, err
		}
	}
	return a.hasCollectivePerm(ctx, permScheduleRead)
}

// canWriteBooking = booker ∪ bookee ∪ source party ∪ schedule:manage override.
// Any of the three normal parties may act on their own booking — the specific
// handler (confirm/decline is bookee-only, cancel is either party) narrows
// further after this gate.
func (a *authz) canWriteBooking(ctx context.Context, b BookingSummary) (bool, error) {
	if a.callerID != "" && (a.callerID == b.BookerPartnerID || a.callerID == b.BookeePartnerID) {
		return true, nil
	}
	if b.SourceKind != "" && b.SourceID != "" {
		if ok, err := a.isSourceParty(ctx, b.SourceKind, b.SourceID); err != nil || ok {
			return ok, err
		}
	}
	return a.hasCollectivePerm(ctx, permScheduleManage)
}

// canManageAvailability = identity (the owning partner) ∪ schedule:manage override.
func (a *authz) canManageAvailability(ctx context.Context, ownerPartnerID string) (bool, error) {
	if a.callerID != "" && a.callerID == ownerPartnerID {
		return true, nil
	}
	return a.hasCollectivePerm(ctx, permScheduleManage)
}

// requireBookingVisible loads a booking and enforces visibility. An absent OR
// invisible booking is a 404 (silent denial, ADR-0099/ADR-0087 §3).
func (d *Deps) requireBookingVisible(w http.ResponseWriter, r *http.Request, a *authz, bookingID string) (BookingSummary, bool) {
	b, err := d.Store.GetBooking(r.Context(), a.collectiveID, bookingID)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "booking not found"})
		return BookingSummary{}, false
	}
	if err != nil {
		d.Logger.Error("booking authz lookup failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return BookingSummary{}, false
	}
	ok, err := a.canSeeBooking(r.Context(), b)
	if err != nil {
		d.Logger.Error("booking visibility check failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
		return BookingSummary{}, false
	}
	if !ok {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "booking not found"})
		return BookingSummary{}, false
	}
	return b, true
}

// requireBookingWrite is requireBookingVisible plus the anchor's write gate —
// visible-but-unwritable is a 403 with a human reason.
func (d *Deps) requireBookingWrite(w http.ResponseWriter, r *http.Request, a *authz, bookingID string) (BookingSummary, bool) {
	b, ok := d.requireBookingVisible(w, r, a, bookingID)
	if !ok {
		return BookingSummary{}, false
	}
	allowed, err := a.canWriteBooking(r.Context(), b)
	if err != nil {
		d.Logger.Error("booking write check failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
		return BookingSummary{}, false
	}
	if !allowed {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "only the booker or bookee can change this booking"})
		return BookingSummary{}, false
	}
	return b, true
}
