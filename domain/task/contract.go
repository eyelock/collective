// Package task defines the TaskAdapter contract that every Track integration
// satisfies (ADR-0066 §2.5).
//
// Symmetric to the discussion package: "Drive" methods are called by the
// gateway after the spine write; "Observe" describes inbound events whose
// origin is the external system.
package task

import (
	"context"
	"errors"

	"github.com/eyelock/collective/domain/contract"
)

// ErrUnsupported is returned by adapters for verbs they cannot meaningfully
// implement. The framework treats it as a no-op, not a failure.
var ErrUnsupported = errors.New("verb not supported by this adapter")

// TaskAdapter is the contract every Task/Track integration satisfies.
// Adding an adapter (Jira, Linear, Asana) means writing a new type that
// implements this interface and registering it.
type TaskAdapter interface {
	// Type returns the discriminator slug ("tickets" | "github-issues").
	Type() string

	// ListContainers returns the adapter's project/repo/team layer.
	// ContainerRef is required on OpenTask — every Task lives in a container.
	ListContainers(ctx context.Context, req contract.ListContainersRequest) (contract.ListContainersResponse, error)

	// --- Drive (Collective-origin) ---

	OpenTask(ctx context.Context, req OpenTaskRequest) (contract.ExternalRef, error)
	// UpdateTask uses optional-field semantics: nil fields mean "no change".
	UpdateTask(ctx context.Context, req UpdateTaskRequest) (contract.ExternalRef, error)
	CommentOnTask(ctx context.Context, req CommentRequest) (contract.ExternalRef, error)
	EditComment(ctx context.Context, req EditCommentRequest) (contract.ExternalRef, error)
	DeleteComment(ctx context.Context, req DeleteCommentRequest) error
	CloseTask(ctx context.Context, req CloseTaskRequest) (contract.ExternalRef, error)

	// --- Observe (external-origin) ---

	StartIngress(ctx context.Context, sw SpineWriter) error
}

// SpineWriter is the callback interface the framework passes to adapters at
// StartIngress time.
type SpineWriter interface {
	AppendTaskStub(ctx context.Context, stub TaskStub) error
	AmendTaskStub(ctx context.Context, ref contract.ExternalRef, fields UpdateTaskRequest) error
	CloseTaskStub(ctx context.Context, ref contract.ExternalRef, closedBy contract.PartnerRef) error
}

// TaskStub is the spine record for an externally-originated task event.
type TaskStub struct {
	SpineID        string
	CollectiveID   string
	ContainerRef   contract.Container
	ExternalRef    contract.ExternalRef
	Author         contract.PartnerRef
	AuthorExternal string
	AuthorStatus   string // "mapped" | "unmapped"
	Title          string
	BodyKind       string // "full" | "snippet"
	Body           string
	Status         string // "open" | "in_progress" | "closed"
	Metadata       *contract.Metadata
}

// --- Drive request types ---

// OpenTaskRequest creates a new task in the adapter.
// ContainerRef is required — every Task lives in a project/repo/team.
type OpenTaskRequest struct {
	SpineID      string
	CollectiveID string
	Author       contract.PartnerRef
	ContainerRef contract.Container
	Title        string
	Body         string
	// Assignee on the spine (ADR-0066 §2.6, ADR-0072 §3). At most one is set;
	// empty string = unassigned. External adapters (github-issues, jira) ignore
	// these — assignment is a spine concept, not part of the adapter wire format.
	AssigneePartner string
	AssigneeAgent   string
	// Source collaboration this task was spawned from (ADR-0073): kind is one of
	// review/consultancy/discussion, id is that thread's UUID. Both empty for a
	// standalone or project-scoped task. Spine-only — external adapters ignore it.
	SourceKind string
	SourceID   string
	Metadata   *contract.Metadata
}

// UpdateTaskRequest uses optional-field semantics: nil fields are not changed.
// This lets a labels-only update skip title/body fields entirely.
type UpdateTaskRequest struct {
	SpineID      string
	CollectiveID string
	UpdatedBy    contract.PartnerRef
	ExternalRef  contract.ExternalRef
	Title        *string
	Body         *string
	// Status normalised vocabulary: "open" | "in_progress" | "closed".
	// Nil means no status change.
	Status *string
	// Assignee on the spine (ADR-0072 §3). Optional-field semantics: nil = no
	// change, a non-nil pointer to "" clears the assignee. At most one of the
	// two is set. External adapters ignore these — assignment is spine-only.
	AssigneePartner *string
	AssigneeAgent   *string
	Metadata        *contract.Metadata
}

// CommentRequest adds a comment to an existing task.
type CommentRequest struct {
	SpineID      string
	CollectiveID string
	Author       contract.PartnerRef
	ExternalRef  contract.ExternalRef
	Body         string
	Metadata     *contract.Metadata
}

// EditCommentRequest replaces a comment body.
type EditCommentRequest struct {
	SpineID      string
	CollectiveID string
	EditedBy     contract.PartnerRef
	ExternalRef  contract.ExternalRef
	NewBody      string
}

// DeleteCommentRequest removes a comment. Adapters that cannot delete
// (e.g. read-only integrations) return ErrUnsupported.
type DeleteCommentRequest struct {
	SpineID      string
	CollectiveID string
	DeletedBy    contract.PartnerRef
	ExternalRef  contract.ExternalRef
}

// CloseTaskRequest marks a task done. Resolution is adapter-specific text
// (e.g. "fixed", "wontfix") stored in external_status on the spine.
type CloseTaskRequest struct {
	SpineID      string
	CollectiveID string
	ClosedBy     contract.PartnerRef
	ExternalRef  contract.ExternalRef
	Resolution   string
}
