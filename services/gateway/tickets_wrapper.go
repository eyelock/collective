// tickets_wrapper.go — composition-root glue for internal/tickets (ADR-0179
// Tier 2 slice 6).
//
// Type aliases keep every unmoved call site compiling unchanged:
// ticketStore/TicketSummary/TicketCommentView/TicketDetail/TicketProjectSummary/
// ticketUpdate/commentInsert are referenced directly by
// spine_writers_tickets_adapter.go and its test files (the `spine_writers`
// domain, not moved in this slice) — the same shape as transitions_wrapper.go's
// transitionInsert/transitionsStore/TransitionView aliases. ticketInsert/
// ticketFilter had no such remaining caller once bindings moved (ADR-0179
// Tier 2 slice 9, handlers_bindings.go was their only other referencer) and
// are removed rather than left as dead aliases.
//
// newTicketAuthz/requireTicketVisible/requireTicketWrite — kept until bindings
// moved (ADR-0179 Tier 2 slice 9) specifically because handlers_bindings.go
// called them directly (ADR-0087 §5) — are gone: bindings now calls
// *tickets.Deps.NewAuthz/RequireVisible/RequireWrite directly (its TicketAuthz
// field), the same exported Deps methods these wrappers used to forward to.
// buildTicketEventPayload (a var alias onto tickets.BuildTicketEventPayload,
// same reason) is gone too — bindings imports tickets.BuildTicketEventPayload
// directly. See ticketsBindingsAdapter below for the other direction (tickets
// calling INTO bindings' own fan-out logic, unaffected by bindings' move).
package main

import (
	"context"
	"net/http"

	"github.com/eyelock/collective/services/gateway/internal/inbound"
	"github.com/eyelock/collective/services/gateway/internal/tickets"
)

type ticketStore = tickets.Store
type TicketSummary = tickets.TicketSummary
type TicketCommentView = tickets.TicketCommentView
type TicketDetail = tickets.TicketDetail
type TicketProjectSummary = tickets.TicketProjectSummary
type ticketUpdate = tickets.TicketUpdate
type commentInsert = tickets.CommentInsert

// ticketsBindingsAdapter is the narrow seam from tickets INTO the bindings
// domain's own comment/status/close fan-out (binding_fanout.go, not moved in
// this slice — bindings is the LAST slice in the ADR-0179 Tier 2 sweep).
// Each method is a direct passthrough to the existing *server method, which
// already carries its own s.bindings == nil guard — this adapter adds no new
// nil-safety, it just narrows the seam tickets sees.
type ticketsBindingsAdapter struct{ srv *server }

func (a ticketsBindingsAdapter) MirrorTaskComment(ctx context.Context, collectiveID, ticketID, spineCommentID, body string) {
	a.srv.mirrorTaskCommentViaBindings(ctx, collectiveID, ticketID, spineCommentID, body)
}

func (a ticketsBindingsAdapter) MirrorTaskStatus(ctx context.Context, collectiveID, ticketID, spineStatus string) {
	a.srv.mirrorTaskStatusViaBindings(ctx, collectiveID, ticketID, spineStatus)
}

func (a ticketsBindingsAdapter) MirrorTaskClose(ctx context.Context, collectiveID, ticketID string) {
	a.srv.mirrorTaskCloseViaBindings(ctx, collectiveID, ticketID)
}

// TaskScopeAdapters resolves the adapters bound to a ticket and the primary
// adapter's badge label, for ADR-0135's read-time external-author resolution
// on a ticket's comments (handlers_tickets.go's original inline logic,
// extracted here since it's a NEW composition-root seam, not an existing
// bindings function). Nil-safe on s.bindings, mirroring the original
// `if s.bindings != nil` guard this replaces.
func (a ticketsBindingsAdapter) TaskScopeAdapters(ctx context.Context, collectiveID, ticketID string) (adapters []string, badge string) {
	if a.srv.bindings == nil {
		return nil, ""
	}
	tbindings, _ := a.srv.bindings.ListTaskBindings(ctx, collectiveID, ticketID)
	return taskScopeAdapters(tbindings)
}

// ticketsExternalAuthorsAdapter forwards to resolveRowAuthors, the
// external_authors domain's own thin package-main wrapper
// (external_authors_wrapper.go, from the move-external_authors slice) —
// kept as-is specifically so that domain's callers, including tickets,
// don't need touching at that domain's own move.
type ticketsExternalAuthorsAdapter struct{ srv *server }

func (a ticketsExternalAuthorsAdapter) ResolveRowAuthors(ctx context.Context, collectiveID string, refs []inbound.ExternalAuthorRef) map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor {
	return a.srv.resolveRowAuthors(ctx, collectiveID, refs)
}

// ticketsSupersessionAdapter forwards to rungSupersededError, the
// transitions domain's own thin package-main wrapper (transitions_wrapper.go)
// — the same shape as consultancy_wrapper.go's consultancySupersessionAdapter.
type ticketsSupersessionAdapter struct{ srv *server }

func (a ticketsSupersessionAdapter) RungSupersededError(ctx context.Context, collectiveID, kind, id string) (bool, string, error) {
	return a.srv.rungSupersededError(ctx, collectiveID, kind, id)
}

func (s *server) ticketsDeps() *tickets.Deps {
	return &tickets.Deps{
		Store:           s.tickets,
		Task:            s.task,
		Perms:           s.perms,
		Parties:         s.parties,
		Collectives:     s.collectives,
		Bindings:        ticketsBindingsAdapter{srv: s},
		ExternalAuthors: ticketsExternalAuthorsAdapter{srv: s},
		Supersession:    ticketsSupersessionAdapter{srv: s},
		Logger:          s.logger,
	}
}

func (s *server) handleListTickets(w http.ResponseWriter, r *http.Request) {
	s.ticketsDeps().HandleListTickets(w, r)
}

func (s *server) handleCreateTicket(w http.ResponseWriter, r *http.Request) {
	s.ticketsDeps().HandleCreateTicket(w, r)
}

func (s *server) handleGetTicket(w http.ResponseWriter, r *http.Request) {
	s.ticketsDeps().HandleGetTicket(w, r)
}

func (s *server) handleUpdateTicket(w http.ResponseWriter, r *http.Request) {
	s.ticketsDeps().HandleUpdateTicket(w, r)
}

func (s *server) handlePromoteTicket(w http.ResponseWriter, r *http.Request) {
	s.ticketsDeps().HandlePromoteTicket(w, r)
}

func (s *server) handleAddComment(w http.ResponseWriter, r *http.Request) {
	s.ticketsDeps().HandleAddComment(w, r)
}

func (s *server) handleCloseTicket(w http.ResponseWriter, r *http.Request) {
	s.ticketsDeps().HandleCloseTicket(w, r)
}
