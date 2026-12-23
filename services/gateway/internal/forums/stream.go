// stream.go — Server-Sent Events for live forum + notification updates
// (ADR-0141, Slice 1b). These emit signal-only "message" pings whenever a
// matching change lands on the LISTEN/NOTIFY hub; the client does a
// since-cursor read on each ping (DB-read-is-truth). Web relays these
// per-user streams to the browser, where the HTMX sse extension turns a ping
// into a fragment fetch.
package forums

import (
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/collective"
)

// sseHeartbeat keeps idle connections (and intermediary proxies) alive and lets a
// dead peer be detected on the next write.
const sseHeartbeat = 25 * time.Second

// HandleDiscussionStream streams change pings for one discussion. Authorized the
// same way as the discussion read (collective scope) — a member who can GET the
// thread can stream it; absent/foreign threads 404.
func (d *Deps) HandleDiscussionStream(w http.ResponseWriter, r *http.Request) {
	collectiveID := collective.CallerUUID(r.Context(), w, d.Collectives, authctx.CollectiveSlug(r.Context()))
	if collectiveID == "" {
		return
	}
	discussionID := r.PathValue("id")
	if _, err := uuid.Parse(discussionID); err != nil {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"status": "denied", "reason": "invalid discussion id"})
		return
	}
	if _, err := d.Store.GetDiscussion(r.Context(), collectiveID, discussionID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.RespondJSON(w, http.StatusNotFound, map[string]string{"status": "denied", "reason": "discussion not found"})
			return
		}
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	d.streamForumEvents(w, r, func(ev forumEvent) bool {
		return ev.Kind == "discussion_message" && ev.DiscussionID == discussionID
	})
}

// HandleNotificationStream streams change pings for the caller's notifications —
// the live bell + per-user feed signal.
func (d *Deps) HandleNotificationStream(w http.ResponseWriter, r *http.Request) {
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "no caller identity"})
		return
	}
	d.streamForumEvents(w, r, func(ev forumEvent) bool {
		return ev.Kind == "notification" && ev.PartnerID == callerID
	})
}

// streamForumEvents holds an SSE connection, writing a "message" event whenever a
// hub event passes match. Signal-only: the data is a bare token; the client reads
// the actual content via its since-cursor endpoint. Returns when the client
// disconnects (r.Context() cancelled) or the subscription closes.
func (d *Deps) streamForumEvents(w http.ResponseWriter, r *http.Request, match func(forumEvent) bool) {
	flusher, ok := w.(http.Flusher)
	if !ok || d.Events == nil {
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "streaming unavailable"})
		return
	}
	// Clear the server WriteTimeout for this long-lived response (the wrapper's
	// Unwrap makes this reach the real connection). Best-effort.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no") // tell nginx/caddy not to buffer the stream
	w.WriteHeader(http.StatusOK)

	events, unsub := d.Events.subscribe()
	defer unsub()

	ctx := r.Context()
	ticker := time.NewTicker(sseHeartbeat)
	defer ticker.Stop()

	if !sseWrite(w, flusher, ": connected\n\n") {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !sseWrite(w, flusher, ": ping\n\n") {
				return
			}
		case ev, ok := <-events:
			if !ok {
				return
			}
			if match(ev) && !sseWrite(w, flusher, "event: message\ndata: 1\n\n") {
				return
			}
		}
	}
}

// sseWrite writes one raw SSE chunk and flushes; returns false on a write error
// (the client has gone — stop the stream).
func sseWrite(w http.ResponseWriter, f http.Flusher, chunk string) bool {
	if _, err := w.Write([]byte(chunk)); err != nil {
		return false
	}
	f.Flush()
	return true
}
