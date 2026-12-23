// bindings_wrapper.go — composition-root glue for internal/bindings
// (ADR-0179 Tier 2 slice 9, the FINAL domain move in the sweep).
//
// Type aliases keep every unmoved call site compiling unchanged:
// bindingStore/DiscussionBinding/TaskBinding are referenced directly by
// spine_writers_bindings_adapter.go (the `spine_writers` domain) and
// external_authors_wrapper.go's taskScopeAdapters (called from tickets_wrapper.go's
// ticketsBindingsAdapter.TaskScopeAdapters) — the same shape as every prior
// slice's alias set (e.g. tickets_wrapper.go's ticketStore/TicketSummary).
//
// mirrorDiscussionViaBindings/mirrorTaskCommentViaBindings/
// mirrorTaskStatusViaBindings/mirrorTaskCloseViaBindings/forumBindingAuthz
// are kept as thin *server forwarding wrappers with their EXACT original
// signatures because forums_wrapper.go's forumsBindingsAdapter and
// tickets_wrapper.go's ticketsBindingsAdapter (the `forums`/`tickets`
// domains, already moved) call them directly — the reverse-caller direction
// this slice's brief calls out. Both adapter files needed ZERO changes.
package main

import (
	"context"
	"net/http"

	"github.com/eyelock/collective/services/gateway/internal/bindings"
)

type bindingStore = bindings.Store
type DiscussionBinding = bindings.DiscussionBinding
type TaskBinding = bindings.TaskBinding

func (s *server) bindingsDeps() *bindings.Deps {
	return &bindings.Deps{
		Store:            s.bindings,
		Collectives:      s.collectives,
		Perms:            s.perms,
		Forums:           s.forums,
		SlackHandles:     s.forumsDeps,
		Tickets:          s.tickets,
		TicketAuthz:      s.ticketsDeps(),
		Integrations:     s.partnerIntegrations,
		IntegrationAuthz: s.integrationsDeps(),
		Echos:            s.echos,
		Logger:           s.logger,
	}
}

// mirrorDiscussionViaBindings forwards to bindingsDeps — forums' own
// postForumMessage (internal/forums/forums.go) calls this exact *server-method
// signature via forumsBindingsAdapter.MirrorDiscussionViaBindings
// (forums_wrapper.go).
func (s *server) mirrorDiscussionViaBindings(ctx context.Context, collectiveID, discussionID, spineMessageID, body, authorLabel, authorPartner string) {
	s.bindingsDeps().MirrorDiscussionViaBindings(ctx, collectiveID, discussionID, spineMessageID, body, authorLabel, authorPartner)
}

// mirrorTaskCommentViaBindings forwards to bindingsDeps — tickets'
// ticketsBindingsAdapter.MirrorTaskComment (tickets_wrapper.go) calls this
// exact *server-method signature.
func (s *server) mirrorTaskCommentViaBindings(ctx context.Context, collectiveID, ticketID, spineCommentID, body string) {
	s.bindingsDeps().MirrorTaskCommentViaBindings(ctx, collectiveID, ticketID, spineCommentID, body)
}

// mirrorTaskStatusViaBindings forwards to bindingsDeps — see
// mirrorTaskCommentViaBindings.
func (s *server) mirrorTaskStatusViaBindings(ctx context.Context, collectiveID, ticketID, spineStatus string) {
	s.bindingsDeps().MirrorTaskStatusViaBindings(ctx, collectiveID, ticketID, spineStatus)
}

// mirrorTaskCloseViaBindings forwards to bindingsDeps — see
// mirrorTaskCommentViaBindings.
func (s *server) mirrorTaskCloseViaBindings(ctx context.Context, collectiveID, ticketID string) {
	s.bindingsDeps().MirrorTaskCloseViaBindings(ctx, collectiveID, ticketID)
}

// forumBindingAuthz forwards to bindingsDeps — forums' forumsBindingsAdapter.
// ForumBindingAuthz (forums_wrapper.go) calls this exact *server-method
// signature.
func (s *server) forumBindingAuthz(ctx context.Context, collectiveID, scopeType, scopeID, callerID string) (owns, manage bool, err error) {
	return s.bindingsDeps().ForumBindingAuthz(ctx, collectiveID, scopeType, scopeID, callerID)
}

func (s *server) handleListForumBindings(w http.ResponseWriter, r *http.Request) {
	s.bindingsDeps().HandleListForumBindings(w, r)
}

func (s *server) handleCreateForumBinding(w http.ResponseWriter, r *http.Request) {
	s.bindingsDeps().HandleCreateForumBinding(w, r)
}

func (s *server) handleListDiscussionBindings(w http.ResponseWriter, r *http.Request) {
	s.bindingsDeps().HandleListDiscussionBindings(w, r)
}

func (s *server) handleCreateDiscussionBinding(w http.ResponseWriter, r *http.Request) {
	s.bindingsDeps().HandleCreateDiscussionBinding(w, r)
}

func (s *server) handleDeleteDiscussionBinding(w http.ResponseWriter, r *http.Request) {
	s.bindingsDeps().HandleDeleteDiscussionBinding(w, r)
}

func (s *server) handleListTaskBindings(w http.ResponseWriter, r *http.Request) {
	s.bindingsDeps().HandleListTaskBindings(w, r)
}

func (s *server) handleCreateTaskBinding(w http.ResponseWriter, r *http.Request) {
	s.bindingsDeps().HandleCreateTaskBinding(w, r)
}

func (s *server) handleDeleteTaskBinding(w http.ResponseWriter, r *http.Request) {
	s.bindingsDeps().HandleDeleteTaskBinding(w, r)
}
