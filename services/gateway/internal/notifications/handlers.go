package notifications

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/collective"
)

// PollCadenceSource is the one-method seam onto the (unmoved, Tier 2) forums
// domain's live-update poll cadence (ADR-0141) — duck-typed so this package
// doesn't need to import forums. Optional: Deps.Forums may be nil, in which
// case HandleList falls back to the default cadence.
type PollCadenceSource interface {
	LivePollSeconds(ctx context.Context, collectiveID string) (int, error)
}

// Deps holds exactly the dependencies the notifications handlers need.
type Deps struct {
	Store       Store
	Forums      PollCadenceSource // nil-safe; see PollCadenceSource
	Collectives collective.Resolver
	Logger      *slog.Logger
}

// HandleList returns the caller's notifications (unseen by default; pass
// ?include_seen=true for full history).
//
//	@Summary      List notifications
//	@Tags         notifications
//	@Produce      json
//	@Security     BearerAuth
//	@Param        include_seen  query     bool   false  "Include already-seen notifications"
//	@Param        limit         query     int    false  "Max items (1–100, default 50)"
//	@Param        offset        query     int    false  "Pagination offset"
//	@Success      200           {array}   View  "Bare array; next page via the RFC 8288 Link header (ADR-0139)"
//	@Router       /v1/notifications [get]
func (d *Deps) HandleList(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	includeSeen := r.URL.Query().Get("include_seen") == "true"
	limit, offset := httpx.ParseLimitOffset(r)
	out, err := d.Store.ListNotifications(r.Context(), collectiveID, callerID, includeSeen, limit+1, offset)
	if err != nil {
		d.Logger.Error("notifications query failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "query failed"})
		return
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
		// Advertise the next page via the Link header (ADR-0139); its presence is
		// the only "has more" signal. The cursor is offset-based for now, opaque
		// behind the URL so a later keyset switch needs no contract change.
		q := url.Values{"limit": {strconv.Itoa(limit)}, "offset": {strconv.Itoa(offset + limit)}}
		if includeSeen {
			q.Set("include_seen", "true")
		}
		httpx.SetNextLink(w, "/v1/notifications", q)
	}
	// live_poll_seconds rides a response HEADER so the web badge/feed pollers get
	// the collective's cadence without an extra round-trip (ADR-0141), while the
	// body stays the bare array the Link-header pagination contract requires
	// (ADR-0139). Nil-guarded + defaulted: a cosmetic value never fails the read.
	pollSecs := 5
	if d.Forums != nil {
		if n, err := d.Forums.LivePollSeconds(r.Context(), collectiveID); err == nil && n >= 2 {
			pollSecs = n
		}
	}
	w.Header().Set("X-Live-Poll-Seconds", strconv.Itoa(pollSecs))
	if out == nil {
		out = []View{}
	}
	httpx.RespondJSON(w, http.StatusOK, out)
}

// HandleMarkSeen marks one notification as seen — caller must be the recipient.
//
//	@Summary      Mark notification seen
//	@Tags         notifications
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id   path      string  true  "Notification UUID"
//	@Success      200  {object}  map[string]string
//	@Failure      404  {object}  map[string]string
//	@Router       /v1/notifications/{id}/seen [post]
func (d *Deps) HandleMarkSeen(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	id := r.PathValue("id")
	if _, err := uuid.Parse(id); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid notification id"})
		return
	}
	affected, err := d.Store.MarkSeen(r.Context(), collectiveID, id, callerID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}
	if affected == 0 {
		httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "notification not found or already seen"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]string{"status": "ok", "id": id})
}

// HandleMarkSeenBySubject clears the caller's unseen notifications for one
// subject — fired by the web thread pages on view, because opening the thread
// IS seeing the notification. Idempotent: 200 with the count, even when zero.
//
//	@Summary      Mark notifications seen by subject
//	@Description  Clears all unseen notifications for the caller on one subject (e.g. opening a thread). Idempotent.
//	@Tags         notifications
//	@Produce      json
//	@Security     BearerAuth
//	@Param        subject_id  path      string  true  "Subject identifier (thread ID, engagement ID, etc.)"
//	@Success      200         {object}  map[string]interface{}
//	@Router       /v1/notifications/subject/{subject_id}/seen [post]
func (d *Deps) HandleMarkSeenBySubject(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	subjectID := r.PathValue("subject_id")
	if subjectID == "" || len(subjectID) > 200 {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid subject id"})
		return
	}
	affected, err := d.Store.MarkSeenBySubject(r.Context(), collectiveID, subjectID, callerID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]any{"status": "ok", "marked": affected})
}

// HandleMarkAllSeen marks every unseen notification for the caller as seen.
//
//	@Summary      Mark all notifications seen
//	@Tags         notifications
//	@Produce      json
//	@Security     BearerAuth
//	@Success      200  {object}  map[string]interface{}
//	@Router       /v1/notifications/seen [put]
func (d *Deps) HandleMarkAllSeen(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	affected, err := d.Store.MarkAllSeen(r.Context(), collectiveID, callerID)
	if err != nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "update failed"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, map[string]any{"status": "ok", "marked_seen": affected})
}
