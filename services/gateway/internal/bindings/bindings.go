// Package bindings implements the discussion_bindings/task_bindings domain
// (ADR-0066 Slice B/E, updated ADR-0070) — the LAST domain moved in the
// ADR-0179 Tier 2 sweep (deliberately: `bindings` was the hub of four of the
// nine original cross-domain pairs, so it moves only once every partner
// domain it touches — tickets, integrations, forums, spine_writers — already
// exports a clean internal/<domain> interface to adopt directly).
//
// File layout:
//
//	bindings.go  package doc, Deps, Store seam, shared types, validAdapters
//	handlers.go  the eight /v1/{forums,discussions,tickets,bindings} HTTP handlers
//	fanout.go    outbound mirroring driven by the binding tables (ADR-0066 Slice E)
//	store.go     PgxStore, the Postgres-backed Store
//
// Cross-domain dependencies (ADR-0179 slice 9, the payoff slice): every one
// of them is a direct import of an already-moved package's exported type —
// Forums (forums.Store) + SlackHandles (forums' own MemberSlackHandle,
// narrowed rather than routed through package main's memberSlackHandle
// wrapper — *forums.Deps already satisfies it structurally), Tickets
// (tickets.Store) + TicketAuthz (*tickets.Deps — its NewAuthz/RequireVisible/
// RequireWrite are exported Deps methods, so the package main
// newTicketAuthz/requireTicketVisible/requireTicketWrite thin wrappers kept
// specifically for this slice are now dead and deleted), Integrations
// (integrations.Store) + IntegrationAuthz (*integrations.Deps —
// RequireIntegrationManage is exported; package main's requireIntegrationManage
// wrapper survives only because llm_config.go also calls it directly), Echos
// (echo.Store), Perms (perms.Checker), Collectives (collective.Resolver).
// Slack/GitHub/JIRA/email adapter clients (adapters/slack, adapters/github-*,
// adapters/jira, adapters/email) are external leaf packages, imported
// directly — never gateway-internal domains.
package bindings

import (
	"context"
	"log/slog"

	"github.com/eyelock/collective/services/gateway/internal/collective"
	"github.com/eyelock/collective/services/gateway/internal/echo"
	"github.com/eyelock/collective/services/gateway/internal/forums"
	"github.com/eyelock/collective/services/gateway/internal/integrations"
	"github.com/eyelock/collective/services/gateway/internal/perms"
	"github.com/eyelock/collective/services/gateway/internal/tickets"
)

// listTruncationLimit mirrors the LIMIT 500 defensive cap on domain-bounded
// list queries in store.go (ADR-0139 S5). #394 interim mitigation: log a
// warning when a list hits the cap, so silent truncation is observable.
const listTruncationLimit = 500

// validAdapters is the set of external systems a BINDING may name
// (createBindingRequest.AdapterType — discussion_bindings/task_bindings, a
// separate concept from a credential's kind, ADR-0180). Credential creation
// validates against internal/integrations' own spinesForKind instead. This
// is a bindings-owned concept (bindings is its sole consumer), relocated here
// from the old flat handlers_integrations.go when integrations moved
// (ADR-0179 Tier 2 slice 4), and moved again with the rest of this file's
// domain at bindings' own move (slice 9).
var validAdapters = map[string]bool{
	"slack":              true,
	"github-issues":      true,
	"email":              true,
	"github-discussions": true,
	"jira":               true,
}

// Store is the data-access seam for both binding tables.
type Store interface {
	// --- Discussion bindings (scope_type: 'forum' | 'discussion') ---

	ListDiscussionBindings(ctx context.Context, collectiveID, scopeType, scopeID string) ([]DiscussionBinding, error)
	// ListBindingsForDiscussion returns every binding that applies to a
	// discussion: its own discussion-scoped rows PLUS its parent forum's
	// forum-scoped rows. This is what the outbound fanout reads.
	ListBindingsForDiscussion(ctx context.Context, collectiveID, discussionID string) ([]DiscussionBinding, error)
	// CreateDiscussionBinding upserts a binding (UNIQUE on scope+adapter).
	// If isPrimary, clears is_primary on existing bindings for that scope first.
	// partnerIntegrationID and containerID are optional (pass nil for unset).
	CreateDiscussionBinding(ctx context.Context, collectiveID, scopeType, scopeID, adapterType, externalRef string, isPrimary bool, partnerIntegrationID, containerID *string, containerProvisioned bool) (string, error)
	// DiscussionBindingScope resolves a binding's scope for manage-authz.
	// found=false when no such binding exists in the collective.
	DiscussionBindingScope(ctx context.Context, collectiveID, bindingID string) (scopeType, scopeID string, found bool, err error)
	DeleteDiscussionBinding(ctx context.Context, collectiveID, bindingID string) error

	// --- Task bindings ---

	ListTaskBindings(ctx context.Context, collectiveID, ticketID string) ([]TaskBinding, error)
	CreateTaskBinding(ctx context.Context, collectiveID, ticketID, adapterType, externalRef string, isPrimary bool, partnerIntegrationID, containerID *string, containerProvisioned bool) (string, error)
	DeleteTaskBinding(ctx context.Context, collectiveID, bindingID string) error
	// UpdateTaskBindingExternalRef materialises a binding's thread ref — the
	// anchor pattern: a repo-only ref (owner/repo) becomes owner/repo/N once
	// the first mirror opens the GitHub issue.
	UpdateTaskBindingExternalRef(ctx context.Context, collectiveID, bindingID, externalRef string) error
	// TaskBindingTicket resolves a binding to its ticket so the delete path can
	// run the ticket-write gate (ADR-0087 §5). found=false when absent.
	TaskBindingTicket(ctx context.Context, collectiveID, bindingID string) (ticketID string, found bool, err error)
}

// DiscussionBinding is the read projection of one discussion_bindings row.
type DiscussionBinding struct {
	ID          string `json:"id"`
	ScopeType   string `json:"scope_type"`
	ScopeID     string `json:"scope_id"`
	AdapterType string `json:"adapter_type"`
	ExternalRef string `json:"external_ref"`
	IsPrimary   bool   `json:"is_primary"`
	CreatedAt   string `json:"created_at"`
	// DeepLink is the resolved external URL for this binding, computed at list
	// time from the adapter type + external_ref (+ Slack workspace identity).
	// Empty when no sensible link exists. Drives the detail-page deep-links.
	DeepLink string `json:"deep_link,omitempty"`
	// PartnerIntegrationID, when non-nil, overrides collective_integrations on
	// the dispatch path — credentials are decrypted from partner_integrations.
	PartnerIntegrationID *string `json:"partner_integration_id,omitempty"`
	// ContainerID is the adapter-specific target container (Slack channel_id,
	// GitHub {owner}/{repo}#{category}). Used when provisioning new threads.
	ContainerID          *string `json:"container_id,omitempty"`
	ContainerProvisioned bool    `json:"container_provisioned,omitempty"`
}

// TaskBinding is the read projection of one task_bindings row.
type TaskBinding struct {
	ID          string `json:"id"`
	TicketID    string `json:"ticket_id"`
	AdapterType string `json:"adapter_type"`
	ExternalRef string `json:"external_ref"`
	IsPrimary   bool   `json:"is_primary"`
	CreatedAt   string `json:"created_at"`
	DeepLink    string `json:"deep_link,omitempty"` // resolved external URL (see DiscussionBinding.DeepLink)
	// PartnerIntegrationID and ContainerID mirror DiscussionBinding semantics.
	PartnerIntegrationID *string `json:"partner_integration_id,omitempty"`
	ContainerID          *string `json:"container_id,omitempty"`
	ContainerProvisioned bool    `json:"container_provisioned,omitempty"`
}

// SlackHandleResolver is the narrow seam onto forums' own member→Slack-handle
// reverse lookup (ADR-0135 Native identity). *forums.Deps satisfies this
// directly (MemberSlackHandle is already an exported Deps method) — no
// package-main wrapper needed, unlike the tickets/integrations authz seams
// below, which forward through the not-fully-exported Authz/RequireIntegrationManage
// call shape.
type SlackHandleResolver interface {
	MemberSlackHandle(ctx context.Context, collectiveID, partnerID, integrationID string) string
}

// Deps holds exactly the dependencies the bindings handlers + fanout need.
type Deps struct {
	Store        Store
	Collectives  collective.Resolver
	Perms        perms.Checker
	Forums       forums.Store
	SlackHandles SlackHandleResolver
	Tickets      tickets.Store
	// TicketAuthz is tickets' own request-scoped authz builder (NewAuthz) and
	// its RequireVisible/RequireWrite gates (ADR-0087 §5: binding writes gate
	// on the bound ticket's visibility/write authz) — *tickets.Deps already
	// exports all three as methods, called directly instead of through the
	// package main newTicketAuthz/requireTicketVisible/requireTicketWrite thin
	// wrappers those methods' own doc comments say were kept ONLY until this
	// slice.
	TicketAuthz  *tickets.Deps
	Integrations integrations.Store
	// IntegrationAuthz is integrations' own RequireIntegrationManage gate (the
	// lender rule, ADR-0086/0091) — *integrations.Deps exports it directly.
	IntegrationAuthz *integrations.Deps
	Echos            echo.Store
	Logger           *slog.Logger
}
