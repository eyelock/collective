// Package discussion defines the DiscussionAdapter contract that every
// Discussion integration satisfies (ADR-0066 §2.4).
//
// "Drive" methods are called by the gateway after the spine write succeeds —
// Collective is the write origin. "Observe" describes how an adapter receives
// events whose origin is the external system; the adapter calls back into
// SpineWriter to trace what happened.
package discussion

import (
	"context"
	"errors"
	"time"

	"github.com/eyelock/collective/domain/contract"
)

// ErrUnsupported is returned by adapters for verbs they cannot meaningfully
// implement (e.g. Email returning ErrUnsupported from EditMessage — you cannot
// unsend an email). The framework treats it as a no-op, not a failure; it
// surfaces as a UX hint rather than an error.
var ErrUnsupported = errors.New("verb not supported by this adapter")

// DiscussionAdapter is the contract every Discussion integration satisfies.
// Adding an adapter (Teams, Mattermost, Confluence) means writing a new type
// that implements this interface and registering it. It must never mean another
// arm in a switch statement.
type DiscussionAdapter interface {
	// Type returns the discriminator slug ("forum" | "slack" | "email").
	// Used in discussion_bindings and dispatch.
	Type() string

	// ListContainers returns the adapter's grouping layer (forum, channel,
	// space). Adapters without a container concept (Email) return an empty
	// response — not an error.
	ListContainers(ctx context.Context, req contract.ListContainersRequest) (contract.ListContainersResponse, error)

	// --- Drive (Collective-origin) ---

	OpenThread(ctx context.Context, req OpenThreadRequest) (contract.ExternalRef, error)
	PostMessage(ctx context.Context, req PostMessageRequest) (contract.ExternalRef, error)
	EditMessage(ctx context.Context, req EditMessageRequest) (contract.ExternalRef, error)
	DeleteMessage(ctx context.Context, req DeleteMessageRequest) error
	ArchiveThread(ctx context.Context, req ArchiveThreadRequest) error

	// --- Observe (external-origin) ---

	// StartIngress starts the adapter's inbound listener (webhook handler,
	// poll loop, events socket). The adapter calls sw when an external event
	// arrives. The framework owns sw; the adapter must not retain it beyond
	// the context lifetime.
	StartIngress(ctx context.Context, sw SpineWriter) error
}

// SpineWriter is the callback interface the framework passes to adapters at
// StartIngress time. Adapters call it to trace externally-originated events
// into the spine.
type SpineWriter interface {
	AppendStub(ctx context.Context, stub SpineStub) error
	AmendStub(ctx context.Context, ref contract.ExternalRef, newSnippet string, editedAt time.Time, meta *contract.Metadata) error
	MarkStubDeleted(ctx context.Context, ref contract.ExternalRef, deletedAt time.Time, deletedBy contract.PartnerRef) error
	ArchiveSpineThread(ctx context.Context, threadRef string, archivedAt time.Time, archivedBy contract.PartnerRef) error
}

// SpineStub is the record appended when an external message arrives.
// The spine always holds at least a stub, regardless of where the full
// content lives.
type SpineStub struct {
	SpineID        string
	CollectiveID   string
	ExternalRef    contract.ExternalRef
	Author         contract.PartnerRef // empty PartnerID when author is unmapped
	AuthorExternal string              // raw external identity when Author.PartnerID is ""
	AuthorStatus   string              // "mapped" | "unmapped"
	BodyKind       string              // "full" | "snippet"
	Body           string
	OccurredAt     time.Time
	Metadata       *contract.Metadata
}

// --- Drive request types ---

// OpenThreadRequest is used to create a new discussion thread in the adapter.
// ContainerRef is nil for container-less adapters (Email).
type OpenThreadRequest struct {
	SpineID      string
	CollectiveID string
	Author       contract.PartnerRef
	Topic        string
	Body         string
	ContainerRef *contract.Container
	Metadata     *contract.Metadata
}

// PostMessageRequest posts a message into an existing thread.
// ExternalRef identifies the thread (ThreadRef) and is the anchor the adapter
// needs to reply into.
type PostMessageRequest struct {
	SpineID      string
	CollectiveID string
	Author       contract.PartnerRef
	Body         string
	ExternalRef  contract.ExternalRef
	Metadata     *contract.Metadata
}

// EditMessageRequest replaces the body of an existing message.
// Adapters that cannot edit (Email) return ErrUnsupported.
type EditMessageRequest struct {
	SpineID      string
	CollectiveID string
	Author       contract.PartnerRef
	NewBody      string
	ExternalRef  contract.ExternalRef // identifies the specific message
	Metadata     *contract.Metadata
}

// DeleteMessageRequest tombstones a message in the external adapter.
// Adapters that cannot delete (Email) return ErrUnsupported.
type DeleteMessageRequest struct {
	SpineID      string
	CollectiveID string
	DeletedBy    contract.PartnerRef
	ExternalRef  contract.ExternalRef
}

// ArchiveThreadRequest marks a thread as closed in the external adapter.
// Adapters that cannot archive (Email) return ErrUnsupported.
type ArchiveThreadRequest struct {
	SpineID      string
	CollectiveID string
	ArchivedBy   contract.PartnerRef
	ExternalRef  contract.ExternalRef
}
