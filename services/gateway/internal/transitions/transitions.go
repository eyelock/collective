package transitions

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/collective"
	"github.com/eyelock/collective/services/gateway/internal/partyclient"
)

// Deps holds exactly the dependencies the transitions handlers need.
type Deps struct {
	Store       Store
	Parties     partyclient.Checker
	Collectives collective.Resolver
	Logger      *slog.Logger
}

// HandleCollabTransitions returns the depth-transition log for a
// collaboration rung.
//
//	GET /v1/collab/{kind}/{id}/transitions
//	    the edges touching the rung as `from` OR `to`, oldest-first.
//
// Authorization reuses each rung's own visibility: the caller must be a party
// to the rung they're asking about (mirroring the slice-1 owner-or-asker
// guard). A non-party gets an EMPTY list, not a 403 — deny-as-absent, so the
// read can't be used to probe whether a chain exists between two other
// parties (NFR10). Writes happen inside the deepening actions (review-open
// from an ask; consultancy accept), never here.
//
// {kind} is the readable rung kind word (ask|review|consultancy). The rung id
// is the caller-facing id: an ask's outbox id, a review's thread id, a
// consultancy's engagement id — the same ids the transition rows store.
//
//	@Summary      List collaboration transitions
//	@Description  Returns the ADR-0074 engagement-depth transitions touching this rung as from or to. Non-parties get an empty list (deny-as-absent, NFR10).
//	@Tags         interactions
//	@Produce      json
//	@Security     BearerAuth
//	@Param        kind  path      string  true  "Rung kind: ask, review, or consultancy"
//	@Param        id    path      string  true  "Rung UUID"
//	@Success      200   {object}  map[string]interface{}
//	@Router       /v1/collab/{kind}/{id}/transitions [get]
func (d *Deps) HandleCollabTransitions(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	kind := r.PathValue("kind")
	id := r.PathValue("id")
	if id == "" {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "missing rung id"})
		return
	}

	// Party guard: only a party to the rung sees its transitions, answered by
	// the central party resolver (ADR-0084/0089) — the rung kind word maps to
	// the resolver kind (ask→collaboration). A non-party, an absent rung, or an
	// unknown kind all get the same empty list as a rung with no transitions —
	// denial is indistinguishable from absence.
	isParty := false
	if resolverKind := rungResolverKind(kind); resolverKind != "" {
		var err error
		isParty, err = d.Parties.IsParty(r.Context(), collectiveID, resolverKind, id, callerID)
		if err != nil {
			d.Logger.Error("transitions party-check failed", "err", err, "kind", kind)
			httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
			return
		}
	}
	if !isParty {
		httpx.RespondJSON(w, http.StatusOK, map[string]any{"transitions": []TransitionView{}})
		return
	}

	edges, err := d.Store.ListTouching(r.Context(), collectiveID, kind, id)
	if err != nil {
		d.Logger.Error("transitions list failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]any{"transitions": edges})
}

// RungSupersededError reports whether the rung (kind+id) has been superseded
// — the dial turned out of it to a deeper rung, so it's frozen and takes no
// new work (the deepest rung wins, ADR-0074). When superseded it returns a
// clear, actionable reason that NAMES the superseding rung by its kind word
// (never a UUID); the caller renders it as the denial. This is the API-tier
// twin of the web-tier freeze (PR #130): enforcing it here covers every
// client — web, raw API, CLI — without per-client duplication. A best-effort
// lookup failure (err != nil) is surfaced so the caller can 500 rather than
// silently let work land on a frozen rung.
//
// Called directly from the reviews and tickets domains (not yet moved) via
// package main's thin forwarding wrapper (transitions_wrapper.go).
func (d *Deps) RungSupersededError(ctx context.Context, collectiveID, kind, id string) (superseded bool, reason string, err error) {
	edge, ok, err := d.Store.OutgoingEdge(ctx, collectiveID, kind, id)
	if err != nil {
		return false, "", err
	}
	if !ok {
		return false, "", nil
	}
	// The stored rung kind (ask/review/consultancy/discussion) IS the user-facing
	// word — name the superseding rung by it, never by its UUID.
	return true, "this " + kind + " has moved on to a " + edge.ToKind +
		" — the conversation and tasks continue there", nil
}

// rungResolverKind maps a readable rung kind word to the central resolver's
// context kind (ADR-0084): an ask is a `collaboration` (keyed by outbox id);
// review and consultancy ids pass through. "" → not a resolvable rung kind,
// which the caller treats as deny-as-absent. The per-kind participant SQL this
// mapping replaces lives in the registry's resolver now (ADR-0089).
func rungResolverKind(kind string) string {
	switch kind {
	case "ask":
		return "collaboration"
	case "review", "consultancy":
		return kind
	default:
		return ""
	}
}
