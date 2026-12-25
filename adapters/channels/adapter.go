// Package channels is the notification-delivery adapter framework (ADR-0030,
// ADR-0122): one ChannelAdapter contract, one concrete adapter per transport
// (email / slack / later teams / …), and a Registry that builds the right
// adapter from a route's resolved credentials at send time.
//
// Per ADR-0122 the adapters live in the shared `adapters` module so they can
// run BEHIND the gateway: the notifier orchestrates the delivery queue but
// never holds credentials — it asks the gateway to dispatch, and the gateway
// (which already decrypts integration creds for the forum fan-out) resolves the
// route's integration, builds the adapter, and sends.
//
// Adding a transport — Teams, WhatsApp, iMessage — means writing a new file with
// a type that implements ChannelAdapter and registering a factory for it. It
// must NEVER mean another arm in a switch statement.
package channels

import (
	"context"
	"fmt"
	"sync"
)

// Delivery outcomes the notifier's drain loop understands and maps onto
// channel_deliveries.status. These are also the dispatch endpoint's verdict
// vocabulary (the gateway returns one; the notifier records it).
const (
	StatusOK               = "ok"                // delivered; stop
	StatusRetry            = "retry"             // transient failure; try again (until the attempt ceiling)
	StatusPermanentFailure = "permanent_failure" // won't succeed on retry (misconfig, bad address)
)

// DeliveryRequest is one notification bound for one address — the adapter's only
// input. It carries no credentials and no queue bookkeeping (the notifier keeps
// the delivery/route ids on its side); the carrier creds are supplied separately
// to the Registry so the same request can be sent over any integration.
type DeliveryRequest struct {
	Address        string // email address; Slack channel id; …
	Type           string // notification_type: question_received, review_turn, …
	SubjectID      string // the question / review-thread id (ADR-0022 cross-channel key)
	Preview        string // human-readable summary
	RecipientName  string // for personalisation
	CollectiveSlug string
	DeepLink       string // URL to the subject in the web UI (built by the notifier)
	ReplyToken     string // proves a reply by email comes from this recipient; empty if none
	ReplyTo        string // the address a reply is routed to its thread by; empty if none
}

// ChannelAdapter delivers a notification over exactly one transport. Type()
// is the adapter slug it handles; Deliver attempts one delivery and returns one
// of the Status* constants (+ an explanatory error on failure). Reach-validation
// is exactly this return value: an adapter that cannot reach its address returns
// Retry/PermanentFailure (ADR-0122 — send-time classification, authoritative).
type ChannelAdapter interface {
	Type() string
	Deliver(ctx context.Context, d DeliveryRequest) (string, error)
}

// AdapterFactory builds a credential-bound adapter for one delivery. Routes
// carry their carrier integration explicitly, so creds differ per send — the
// factory takes the decrypted creds map and returns a ready adapter.
type AdapterFactory func(creds map[string]string) ChannelAdapter

// Registry maps adapter slug → factory. Register is safe for concurrent use.
// Unlike a long-lived adapter pool, factories let each delivery bind to its own
// route's credentials (ADR-0122: per-route resolution, no global token).
type Registry struct {
	mu        sync.RWMutex
	factories map[string]AdapterFactory
}

// NewRegistry returns an empty registry; register one factory per adapter slug.
func NewRegistry() *Registry {
	return &Registry{factories: make(map[string]AdapterFactory)}
}

// Register adds or replaces the factory for an adapter slug. Safe for concurrent use.
func (r *Registry) Register(adapterType string, f AdapterFactory) {
	r.mu.Lock()
	r.factories[adapterType] = f
	r.mu.Unlock()
}

// Dispatch builds the adapter for adapterType from creds and delivers d. An
// unknown adapter is a permanent failure (no factory will ever handle it).
func (r *Registry) Dispatch(ctx context.Context, adapterType string, creds map[string]string, d DeliveryRequest) (string, error) {
	r.mu.RLock()
	f, ok := r.factories[adapterType]
	r.mu.RUnlock()
	if !ok {
		return StatusPermanentFailure, fmt.Errorf("unknown adapter: %s", adapterType)
	}
	return f(creds).Deliver(ctx, d)
}
