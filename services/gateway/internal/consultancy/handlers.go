// handlers.go — accept/decline/resolve/list/get for consultancy engagements.
// Proposal + turn logic lives in consultancy.go.
package consultancy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/collective"
)

// HandleAcceptConsultancy moves a consultancy engagement from proposed → accepted.
//
//	@Summary      Accept consultancy proposal
//	@Description  The client accepts the provider's proposed consultancy terms. Only the client partner can call this.
//	@Tags         consultancy
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Engagement UUID"
//	@Success      200  {object}  map[string]string
//	@Failure      403  {object}  map[string]string
//	@Failure      404  {object}  map[string]string
//	@Failure      409  {object}  map[string]string
//	@Router       /v1/consultancies/{id}/accept [post]
func (d *Deps) HandleAcceptConsultancy(w http.ResponseWriter, r *http.Request) {
	d.transitionConsultancy(w, r, "proposed", "accepted", roleClient)
}

// HandleDeclineConsultancy moves a consultancy engagement from proposed → declined.
//
//	@Summary      Decline consultancy proposal
//	@Description  The client declines the provider's proposed terms. Only the client partner can call this.
//	@Tags         consultancy
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Engagement UUID"
//	@Success      200  {object}  map[string]string
//	@Failure      403  {object}  map[string]string
//	@Failure      404  {object}  map[string]string
//	@Failure      409  {object}  map[string]string
//	@Router       /v1/consultancies/{id}/decline [post]
func (d *Deps) HandleDeclineConsultancy(w http.ResponseWriter, r *http.Request) {
	d.transitionConsultancy(w, r, "proposed", "declined", roleClient)
}

// HandleResolveConsultancy moves a consultancy engagement from accepted → resolved.
//
//	@Summary      Resolve consultancy engagement
//	@Description  Either party can resolve an accepted engagement.
//	@Tags         consultancy
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Engagement UUID"
//	@Success      200  {object}  map[string]string
//	@Failure      404  {object}  map[string]string
//	@Failure      409  {object}  map[string]string
//	@Router       /v1/consultancies/{id}/resolve [post]
func (d *Deps) HandleResolveConsultancy(w http.ResponseWriter, r *http.Request) {
	d.transitionConsultancy(w, r, "accepted", "resolved", roleEither)
}

type allowedRole int

const (
	roleClient allowedRole = iota
	roleEither
)

func (d *Deps) transitionConsultancy(w http.ResponseWriter, r *http.Request, fromStatus, toStatus string, who allowedRole) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	engagementID := r.PathValue("id")
	if _, err := uuid.Parse(engagementID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid engagement id"})
		return
	}

	provider, client, agentID, agentName, status, err := d.Store.LoadEngagementForAction(r.Context(), collectiveID, engagementID)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "engagement not found"})
		return
	}
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	// Party guard via the central resolver (ADR-0084/0089) — non-party → the
	// same 404 as an absent engagement. The client-only role gate below is a
	// business rule layered on top, not party membership; it stays.
	isParty, err := d.Parties.IsParty(r.Context(), collectiveID, "consultancy", engagementID, callerID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
		return
	}
	if !isParty {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "engagement not found"})
		return
	}
	if who == roleClient && callerID != client {
		httpx.RespondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "only the client can " + verbFor(toStatus) + " a proposal"})
		return
	}
	if status != fromStatus {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": "engagement is " + status})
		return
	}

	outboxID := uuid.New().String()
	occurredAt := time.Now().UTC().Format(time.RFC3339Nano)
	otherParty := client
	if callerID == client {
		otherParty = provider
	}
	resultBody, _ := json.Marshal(map[string]any{"engagement_id": engagementID, "other_party": otherParty, "message": "engagement " + toStatus})
	agent := Agent{ID: agentID, Name: agentName, OwnerPartner: provider}
	resolvedBy := ""
	if toStatus == "resolved" {
		resolvedBy = callerID
	}
	payload := consultancyEvent(outboxID, collectiveID, callerID, agent, provider, toStatus, json.RawMessage(`{}`), resultBody, occurredAt)

	affected, err := d.Store.SetStatus(r.Context(), collectiveID, engagementID, fromStatus, toStatus, resolvedBy, outboxID, payload)
	if err != nil {
		d.Logger.Error("consultancy transition failed", "err", err, "to", toStatus)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "transition failed"})
		return
	}
	if affected == 0 {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"status": "denied", "reason": "engagement is no longer " + fromStatus})
		return
	}

	// ADR-0074 slice 3 — accept is the free→paid boundary. When the engagement
	// graduated from a review (carries a source chain), record the depth
	// transition. Accept is guarded on status='proposed' (SetStatus returned
	// affected>0 only for the one caller that actually flipped proposed→accepted),
	// so the write happens exactly once across concurrent/repeat attempts; the
	// CountEdge guard is belt-and-braces against a manual re-record. The transition
	// is best-effort relative to the accept that already committed: a log here
	// must not fail the accept the client just performed.
	if toStatus == "accepted" {
		d.recordGraduation(r.Context(), collectiveID, engagementID, callerID)
	}

	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "engagement_id": engagementID, "new_status": toStatus})
}

// recordGraduation writes the free→paid depth transition for a consultancy that
// graduated from a review (ADR-0074 slice 3), idempotently. Called only after a
// committed proposed→accepted flip. The engagement's source linkage names the
// review rung (from: review/<id>); the consultancy is the rung that now carries
// it (to: consultancy/<id>); the accepter is the actor. A standalone consultancy
// (no source) records nothing — the log stays = facts that changed the dial.
func (d *Deps) recordGraduation(ctx context.Context, collectiveID, engagementID, accepterID string) {
	sourceKind, sourceID, err := d.Store.LoadEngagementSource(ctx, collectiveID, engagementID)
	if err != nil {
		d.Logger.Error("graduation source lookup failed", "err", err, "engagement_id", engagementID)
		return
	}
	if sourceKind != "review" || sourceID == "" {
		return // standalone consultancy — no dial to record.
	}
	// Idempotency: re-accept must not double-write. The exact edge is unique per
	// (review→consultancy, depth); skip if it's already logged.
	n, err := d.Supersession.CountEdge(ctx, collectiveID, "review", sourceID, "consultancy", engagementID, "depth")
	if err != nil {
		d.Logger.Error("graduation idempotency check failed", "err", err)
		return
	}
	if n > 0 {
		return
	}
	if err := d.Supersession.InsertTransition(ctx, GraduationEdge{
		CollectiveID: collectiveID,
		FromKind:     "review",
		FromID:       sourceID,
		ToKind:       "consultancy",
		ToID:         engagementID,
		Dial:         "depth",
		FromValue:    "free",
		ToValue:      "paid",
		ActorKind:    "partner",
		ActorID:      accepterID,
		Reason:       "consultancy accepted — the engagement graduated to paid",
	}); err != nil {
		d.Logger.Error("graduation transition write failed", "err", err, "engagement_id", engagementID)
	}
}

func verbFor(toStatus string) string {
	if toStatus == "declined" {
		return "decline"
	}
	return "accept"
}

// HandleListConsultancy returns the caller's consultancy engagements.
//
//	@Summary      List consultancy engagements
//	@Tags         consultancy
//	@Produce      json
//	@Security     BearerAuth
//	@Param        status  query     string  false  "Filter by status (proposed, accepted, declined, resolved)"
//	@Success      200     {object}  map[string]interface{}
//	@Router       /v1/consultancies [get]
func (d *Deps) HandleListConsultancy(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	limit, offset := httpx.ParseLimitOffset(r)
	out, err := d.Store.ListEngagements(r.Context(), collectiveID, callerID, r.URL.Query().Get("status"), limit+1, offset)
	if err != nil {
		d.Logger.Error("consultancy list query failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
		next := r.URL.Query()
		next.Set("limit", strconv.Itoa(limit))
		next.Set("offset", strconv.Itoa(offset+limit))
		httpx.SetNextLink(w, r.URL.Path, next)
	}
	httpx.RespondJSON(w, http.StatusOK, out)
}

// HandleGetConsultancy returns one consultancy engagement with its turns and SLA breaches.
//
//	@Summary      Get consultancy engagement
//	@Tags         consultancy
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Engagement UUID"
//	@Success      200  {object}  map[string]interface{}
//	@Failure      404  {object}  map[string]string
//	@Router       /v1/consultancies/{id} [get]
func (d *Deps) HandleGetConsultancy(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	engagementID := r.PathValue("id")
	if _, err := uuid.Parse(engagementID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid engagement id"})
		return
	}
	summary, err := d.Store.GetEngagement(r.Context(), collectiveID, engagementID)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "engagement not found"})
		return
	}
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	// Party guard via the central resolver (ADR-0084/0089) — non-party → the
	// same 404 as an absent engagement (NFR10).
	isParty, err := d.Parties.IsParty(r.Context(), collectiveID, "consultancy", engagementID, callerID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "permission check failed"})
		return
	}
	if !isParty {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "engagement not found"})
		return
	}
	turns, err := d.Store.ListTurns(r.Context(), engagementID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "turns query failed"})
		return
	}
	breaches, err := d.Store.ListBreaches(r.Context(), engagementID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "breaches query failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, consultancyDetail{ConsultancySummary: summary, Turns: turns, Breaches: breaches})
}
