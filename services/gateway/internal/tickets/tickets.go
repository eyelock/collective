// Package tickets implements the Tickets domain (ADR-0066 slice 4, ADR-0072,
// ADR-0073, ADR-0087; extracted ADR-0179 Tier 2 slice 6).
//
// File layout:
//
//	tickets.go   package doc, Deps, Store seam, shared types
//	handlers.go  the seven /v1/tickets HTTP handlers
//	authz.go     ADR-0087 anchor-decides-the-gate authorization
//	adapter.go   DiscussionAdapter — the domain/task.TaskAdapter implementation
//	store.go     PgxStore, the Postgres-backed Store
//
// This is the first genuinely bidirectional pair in the ADR-0179 Tier 2
// sweep: tickets calls INTO the still-flat bindings domain (comment/status/
// close fan-out to bound external adapters, ADR-0087 §5's read-time author
// resolution), and bindings (handlers_bindings.go, not moved — bindings is
// the LAST slice in this sweep) calls directly INTO tickets' own authz
// (newTicketAuthz/requireTicketVisible/requireTicketWrite). BindingsMirror is
// the narrow seam for the first direction; the thin *server wrappers in
// package main's tickets_wrapper.go (newTicketAuthz etc., unchanged exact
// signatures) are the second — the same shape as internal/consultancy's
// SupersessionChecker seam onto transitions, doubled up because this slice
// needs both directions at once.
package tickets

import (
	"context"
	"log/slog"

	"github.com/eyelock/collective/domain/task"
	"github.com/eyelock/collective/services/gateway/internal/collective"
	"github.com/eyelock/collective/services/gateway/internal/inbound"
	"github.com/eyelock/collective/services/gateway/internal/partyclient"
	"github.com/eyelock/collective/services/gateway/internal/perms"
)

// rowScanner is satisfied by both pgx.Row and pgx.Rows — duplicated from
// review_store.go (ADR-0179 Stage 0b): a generic pgx-shaped interface, not
// review domain logic. review_store.go keeps its own copy until review moves.
type rowScanner interface {
	Scan(dest ...any) error
}

// Store is the data-access seam for tickets.
type Store interface {
	// ListProjects returns the active projects in the collective (ticket containers).
	ListProjects(ctx context.Context, collectiveID string) ([]TicketProjectSummary, error)
	// CreateTicket inserts a ticket row + outbox event atomically.
	CreateTicket(ctx context.Context, t TicketInsert, payloadJSON []byte) error
	// GetTicket loads one ticket with project join and comment count.
	// pgx.ErrNoRows when absent.
	GetTicket(ctx context.Context, collectiveID, ticketID string) (TicketSummary, error)
	// ListTickets returns tickets filtered by the optional fields in f,
	// most-recently-updated first, bounded by limit/offset (ADR-0139) — the
	// caller may need several raw batches per page since visibility filtering
	// (ADR-0087) happens after this fetch and can shrink a batch below limit.
	ListTickets(ctx context.Context, collectiveID string, f TicketFilter, limit, offset int) ([]TicketSummary, error)
	// UpdateTicket applies optional-field semantics and emits a ticket.updated event.
	UpdateTicket(ctx context.Context, collectiveID, ticketID string, fields TicketUpdate, outboxID string, payloadJSON []byte) error
	// GetTicketLifecycle returns the current lifecycle ('draft' | 'ticket') of a
	// ticket. pgx.ErrNoRows when absent. Used by the bind path to decide whether
	// an auto-promote is needed.
	GetTicketLifecycle(ctx context.Context, collectiveID, ticketID string) (string, error)
	// PromoteTicket sets lifecycle='ticket' (idempotent) and emits a
	// ticket.promoted event atomically. No-op on the lifecycle column when
	// already a ticket, but still records the event for the audit chain.
	PromoteTicket(ctx context.Context, collectiveID, ticketID, outboxID string, payloadJSON []byte) error
	// AddComment inserts a comment, bumps ticket updated_at, and emits outbox event atomically.
	AddComment(ctx context.Context, c CommentInsert, payloadJSON []byte) error
	// ListComments returns a ticket's non-deleted comments in posted order.
	ListComments(ctx context.Context, ticketID string) ([]TicketCommentView, error)
	// UpdateCommentByExternalRef updates the body of the inbound comment sel
	// names.
	UpdateCommentByExternalRef(ctx context.Context, sel CommentSelector, newBody string) error
	// TombstoneCommentByExternalRef marks a comment deleted (sets deleted_at).
	TombstoneCommentByExternalRef(ctx context.Context, sel CommentSelector) error
	// CloseTicket sets status=closed + external_status and emits a ticket.closed event atomically.
	CloseTicket(ctx context.Context, collectiveID, ticketID, resolution, outboxID string, payloadJSON []byte) error
	// AgentOwner returns the owner partner of an agent in the collective —
	// the ADR-0074 owner step-in lookup for agent-assigned tasks (ADR-0087).
	// found=false when the agent does not exist.
	AgentOwner(ctx context.Context, collectiveID, agentID string) (ownerPartner string, found bool, err error)
}

// TicketProjectSummary is the read projection of a project (ticket container).
type TicketProjectSummary struct {
	ID          string `json:"project_id"`
	Slug        string `json:"slug"`
	DisplayName string `json:"display_name"`
	Description string `json:"description"`
	Status      string `json:"status"`
}

// TicketSummary is the read projection of one ticket.
//
// ProjectID/ProjectSlug/ProjectName are empty for standalone tasks (ADR-0072 §2:
// project_id is now nullable). AssigneePartner/AssigneeAgent are empty when
// unassigned (at most one is set — tickets_one_assignee CHECK).
type TicketSummary struct {
	ID                string `json:"ticket_id"`
	ProjectID         string `json:"project_id,omitempty"`
	ProjectSlug       string `json:"project_slug,omitempty"`
	ProjectName       string `json:"project_name,omitempty"`
	Title             string `json:"title"`
	Body              string `json:"body"`
	Status            string `json:"status"`
	ExternalStatus    string `json:"external_status,omitempty"`
	Lifecycle         string `json:"lifecycle"`
	AssigneePartner   string `json:"assignee_partner,omitempty"`
	AssigneeAgent     string `json:"assignee_agent,omitempty"`
	SourceKind        string `json:"source_kind,omitempty"`
	SourceID          string `json:"source_id,omitempty"`
	CreatedBy         string `json:"created_by"`
	CreatedByUsername string `json:"created_by_username"`
	CreatedAt         string `json:"created_at"`
	UpdatedAt         string `json:"updated_at"`
	CommentCount      int    `json:"comment_count"`
}

// TicketDetail embeds TicketSummary with its comments.
type TicketDetail struct {
	TicketSummary
	Comments []TicketCommentView `json:"comments"`
}

// TicketCommentView is the read projection of one ticket comment.
type TicketCommentView struct {
	ID              string `json:"comment_id"`
	AuthorPartner   string `json:"author_partner,omitempty"`
	AuthorUsername  string `json:"author_username,omitempty"`
	AuthorAgent     string `json:"author_agent,omitempty"`
	AuthorAgentName string `json:"author_agent_name,omitempty"`
	// AuthorExternal is the external handle for inbound stubs whose author
	// maps to no Partner (GitHub login etc.) — ADR-0066 §stubs. Cleared at read
	// time when the handle resolves to a member (ADR-0135).
	AuthorExternal string         `json:"author_external,omitempty"`
	ExternalOrigin inbound.Origin `json:"-"`
	// AuthorSource labels where a still-unmapped external author came from, for
	// the badge ("GitHub" | "Slack"). Empty when the author is mapped/resolved.
	AuthorSource string `json:"author_source,omitempty"`
	Body         string `json:"body"`
	CreatedAt    string `json:"created_at"`
}

// TicketInsert holds the fields for creating a new ticket.
//
// ProjectID is "" for a standalone task (project_id is nullable, ADR-0072 §2).
// AssigneePartner/AssigneeAgent are "" when unassigned (at most one set).
// Lifecycle defaults to "draft" when "" (ADR-0072 §1, Model B).
type TicketInsert struct {
	TicketID        string
	CollectiveID    string
	ProjectID       string
	Title           string
	Body            string
	CreatedBy       string
	AssigneePartner string
	AssigneeAgent   string
	Lifecycle       string
	// Source collaboration this task was spawned from (ADR-0073). Both "" for a
	// standalone/project task; a kind+id pair links it to a review/consultancy/
	// discussion so that thread's Tasks list can find it.
	SourceKind string
	SourceID   string
	OutboxID   string
}

// TicketUpdate uses optional-field semantics: nil means no change.
//
// For the nullable/clearable columns (ProjectID, AssigneePartner, AssigneeAgent)
// a non-nil pointer to "" CLEARS the column (→ NULL); nil leaves it untouched.
// Setting AssigneePartner and AssigneeAgent both non-empty is rejected by the
// tickets_one_assignee CHECK at the DB.
type TicketUpdate struct {
	Title           *string
	Body            *string
	Status          *string
	ProjectID       *string
	AssigneePartner *string
	AssigneeAgent   *string
	Lifecycle       *string
}

// TicketFilter holds the optional list filters for ListTickets. Zero-value
// fields are not applied. ProjectID may be the sentinel ProjectNone to
// match standalone tasks (project_id IS NULL). AssigneeAgents accepts multiple
// ids for the "me + my agents" view (matched with = ANY).
type TicketFilter struct {
	ProjectID       string
	Status          string
	Lifecycle       string
	AssigneePartner string
	AssigneeAgents  []string
	// SourceKind + SourceID list a single collaboration's tasks (ADR-0073). Both
	// must be set together; either alone is ignored.
	SourceKind string
	SourceID   string
}

// ProjectNone is the ProjectID sentinel meaning "standalone only"
// (project_id IS NULL).
const ProjectNone = "none"

// CommentSelector names the stored comment an inbound edit or delete may
// change: one on the ticket the delivery resolves to.
type CommentSelector struct {
	CollectiveID string
	TicketID     string
	ExternalRef  string
	Adapter      string
	// Personal restricts the change to comments that arrived through
	// IntegrationID.
	Personal      bool
	IntegrationID string
}

// CommentInsert holds the fields for creating a new ticket comment.
type CommentInsert struct {
	CommentID     string
	TicketID      string
	CollectiveID  string
	AuthorPartner string // "" when agent authored
	AuthorAgent   string // "" when partner authored
	// AuthorExternal carries the external author handle for inbound stubs
	// whose author maps to no Partner — the one_author CHECK accepts
	// external-only authorship (author_status 'unmapped', ADR-0066 §stubs).
	AuthorExternal string
	Body           string
	OutboxID       string
	ExternalRef    string // "" for Collective-origin; set for inbound (e.g. "comment:99")
	// InboundAdapter and Origin record what an inbound comment arrived through.
	InboundAdapter string
	Origin         inbound.Origin
}

// BindingsMirror is the narrow seam onto the bindings domain — not moved in
// this slice (bindings is the LAST slice in the ADR-0179 Tier 2 sweep). All
// four methods are bindings' own logic (binding_fanout.go): comment/status/
// close fan-out to every external adapter bound to a ticket, and the
// adapter-badge lookup ADR-0087 §5's read-time external-author resolution
// needs on a ticket's comments. package main's ticketsBindingsAdapter
// (tickets_wrapper.go) forwards to the unmoved mirrorTaskCommentViaBindings/
// mirrorTaskStatusViaBindings/mirrorTaskCloseViaBindings (binding_fanout.go)
// and to a new thin helper built from the same nil-safety those already have.
type BindingsMirror interface {
	MirrorTaskComment(ctx context.Context, collectiveID, ticketID, spineCommentID, body string)
	MirrorTaskStatus(ctx context.Context, collectiveID, ticketID, spineStatus string)
	MirrorTaskClose(ctx context.Context, collectiveID, ticketID string)
	// TaskScopeAdapters resolves the distinct external adapters bound to a
	// ticket and the primary adapter's badge label — package main's
	// taskScopeAdapters(ListTaskBindings(...)) (external_authors_wrapper.go +
	// binding_store.go), degrading to (nil, "") when bindings isn't wired
	// (mirrors the original nil-safe `if s.bindings != nil` guard).
	TaskScopeAdapters(ctx context.Context, collectiveID, ticketID string) (adapters []string, badge string)
}

// ExternalAuthorsResolver is the narrow seam onto the external_authors
// domain's read-time author resolution (ADR-0135) — package main's
// resolveRowAuthors (external_authors_wrapper.go, kept as its own thin
// wrapper specifically so that domain's callers, including tickets, don't
// need touching at that domain's own move).
type ExternalAuthorsResolver interface {
	ResolveRowAuthors(ctx context.Context, collectiveID string, refs []inbound.ExternalAuthorRef) map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor
}

// SupersessionChecker is the narrow seam onto the transitions domain's
// ADR-0074 freeze gate — the same seam shape as internal/consultancy's
// SupersessionChecker (package main's rungSupersededError, transitions_wrapper.go).
type SupersessionChecker interface {
	RungSupersededError(ctx context.Context, collectiveID, kind, id string) (superseded bool, reason string, err error)
}

// Deps holds exactly the dependencies the tickets handlers need.
type Deps struct {
	Store           Store
	Task            task.TaskAdapter
	Perms           perms.Checker
	Parties         partyclient.Checker
	Collectives     collective.Resolver
	Bindings        BindingsMirror
	ExternalAuthors ExternalAuthorsResolver
	Supersession    SupersessionChecker
	Logger          *slog.Logger
}
