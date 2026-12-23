// events.go — the live-event substrate for forum + notification streaming
// (ADR-0141, Slice 1b). A single dedicated LISTEN connection on the Postgres
// pg_notify channel feeds an in-process hub; SSE handlers subscribe and filter
// by discussion_id / partner_id. The signal carries only ids — the authoritative
// content always comes from a since-cursor read (signal-only, DB-read-is-truth).
//
// The hub is the first adapter behind the Subscriber port (ADR-0066); a
// dedicated broker (NATS/Redis) can replace the LISTEN/NOTIFY source later
// without touching the SSE handlers.
package forums

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// forumEvent is one decoded change signal off the pg_notify channel.
type forumEvent struct {
	Kind         string // "discussion_message" | "notification"
	DiscussionID string // set when Kind == "discussion_message"
	PartnerID    string // set when Kind == "notification"
}

// Subscriber is the subscription port the SSE handlers depend on, so they can
// be tested without a live LISTEN connection.
type Subscriber interface {
	// subscribe returns a receive channel of events and an unsubscribe func that
	// MUST be called when the consumer is done (drops the subscription, closes the
	// channel). The channel is buffered; a slow consumer drops signals rather than
	// blocking the listener — the consumer's since-cursor read still catches up.
	subscribe() (<-chan forumEvent, func())
}

// EventHub fans LISTEN/NOTIFY signals out to many in-process subscribers.
// Safe for concurrent subscribe / unsubscribe / broadcast.
type EventHub struct {
	mu   sync.Mutex
	subs map[int]chan forumEvent
	next int
}

func NewEventHub() *EventHub {
	return &EventHub{subs: map[int]chan forumEvent{}}
}

func (h *EventHub) subscribe() (<-chan forumEvent, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	id := h.next
	h.next++
	ch := make(chan forumEvent, 16)
	h.subs[id] = ch
	return ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if c, ok := h.subs[id]; ok {
			delete(h.subs, id)
			close(c)
		}
	}
}

func (h *EventHub) broadcast(ev forumEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, ch := range h.subs {
		select {
		case ch <- ev:
		default:
			// Slow consumer: drop the signal rather than block the listener. The
			// SSE client's since-cursor read (and its poll fallback) still catches up.
		}
	}
}

// ListenEvents holds a dedicated connection LISTENing on mcp_resource_updated
// and broadcasts decoded signals to the hub until ctx is cancelled, reconnecting
// with a short backoff. A standalone pgx.Conn (NOT the request pool) so a
// permanently-held LISTEN connection never starves the pool (default max 4).
func ListenEvents(ctx context.Context, dsn string, hub *EventHub, logger *slog.Logger) {
	for ctx.Err() == nil {
		if err := listenEventsOnce(ctx, dsn, hub, logger); err != nil && ctx.Err() == nil {
			logger.Warn("forum-events listener dropped; retrying", "err", err)
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
			}
		}
	}
}

func listenEventsOnce(ctx context.Context, dsn string, hub *EventHub, logger *slog.Logger) error {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(ctx, "LISTEN mcp_resource_updated"); err != nil {
		return err
	}
	logger.Info("forum-events: LISTEN mcp_resource_updated")
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		if ev, ok := decodeForumNotify(n.Payload); ok {
			hub.broadcast(ev)
		}
	}
}

// decodeForumNotify parses the shared mcp_resource_updated payload, keeping only
// the two forum-relevant discriminants (the channel also carries inbox/request
// types for other consumers).
func decodeForumNotify(payload string) (forumEvent, bool) {
	var p struct {
		Type         string `json:"type"`
		DiscussionID string `json:"discussion_id"`
		PartnerID    string `json:"partner_id"`
	}
	if err := json.Unmarshal([]byte(payload), &p); err != nil {
		return forumEvent{}, false
	}
	switch p.Type {
	case "discussion_message":
		return forumEvent{Kind: p.Type, DiscussionID: p.DiscussionID}, true
	case "notification":
		return forumEvent{Kind: p.Type, PartnerID: p.PartnerID}, true
	}
	return forumEvent{}, false
}
