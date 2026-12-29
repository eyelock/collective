// spine_writers_wrapper.go — discussionSpineWriter/taskSpineWriter are
// constructed directly (not moving in this slice — webhooks is slice 2 of
// ADR-0179 Tier 2) by handlers_webhooks.go and handlers_webhooks_test.go as
// &discussionSpineWriter{srv: s, collectiveID: ..., channelType: ...} /
// &taskSpineWriter{srv: s, collectiveID: ...} — roughly 4 real call sites
// plus ~13 test call sites. Kept as thin package-main wrapper types with the
// EXACT original field shape (srv *server, not Deps) so every one of those
// call sites keeps compiling with zero changes. Each method builds an
// internal/spinewriters.Deps from *server's own fields and delegates.
package main

import (
	"context"
	"time"

	"github.com/eyelock/collective/domain/contract"
	disc "github.com/eyelock/collective/domain/discussion"
	"github.com/eyelock/collective/domain/task"
	"github.com/eyelock/collective/services/gateway/internal/inbound"
	"github.com/eyelock/collective/services/gateway/internal/spinewriters"
)

// spineWritersDeps builds an internal/spinewriters.Deps from *server's own
// fields, adapting the still-flat bindings/forums/tickets stores. Bindings
// is only wrapped when s.bindings is non-nil, so spinewriters.Deps.Bindings
// stays a nil interface (not a non-nil adapter wrapping a nil store) when
// the field is unset — preserving the original `if w.srv.bindings != nil`
// nil-check now living as `if w.Bindings != nil` inside the moved package.
func (s *server) spineWritersDeps() spinewriters.Deps {
	d := spinewriters.Deps{
		Logger:          s.logger,
		Echos:           s.echos,
		Forums:          spineWritersForumsAdapter{store: s.forums},
		Tickets:         spineWritersTicketsAdapter{store: s.tickets},
		InboundResolver: s.inboundResolver,
		Proofs:          s.commentProofs,
	}
	if s.bindings != nil {
		d.Bindings = spineWritersBindingsAdapter{store: s.bindings}
	}
	return d
}

// discussionSpineWriter implements domain/discussion.SpineWriter by
// delegating to internal/spinewriters.DiscussionWriter.
type discussionSpineWriter struct {
	srv          *server
	collectiveID string
	channelType  string // "slack" | "email" | "github-discussions" — for identity lookup
	via          inbound.Via
}

func (w *discussionSpineWriter) inner() *spinewriters.DiscussionWriter {
	return &spinewriters.DiscussionWriter{
		Deps:         w.srv.spineWritersDeps(),
		CollectiveID: w.collectiveID,
		ChannelType:  w.channelType,
		Via:          w.via,
	}
}

func (w *discussionSpineWriter) AppendStub(ctx context.Context, stub disc.SpineStub) error {
	return w.inner().AppendStub(ctx, stub)
}

func (w *discussionSpineWriter) AmendStub(ctx context.Context, ref contract.ExternalRef, newBody string, editedAt time.Time, meta *contract.Metadata) error {
	return w.inner().AmendStub(ctx, ref, newBody, editedAt, meta)
}

func (w *discussionSpineWriter) MarkStubDeleted(ctx context.Context, ref contract.ExternalRef, deletedAt time.Time, deletedBy contract.PartnerRef) error {
	return w.inner().MarkStubDeleted(ctx, ref, deletedAt, deletedBy)
}

func (w *discussionSpineWriter) ArchiveSpineThread(ctx context.Context, threadRef string, archivedAt time.Time, archivedBy contract.PartnerRef) error {
	return w.inner().ArchiveSpineThread(ctx, threadRef, archivedAt, archivedBy)
}

// taskSpineWriter implements domain/task.SpineWriter by delegating to
// internal/spinewriters.TaskWriter.
type taskSpineWriter struct {
	srv          *server
	collectiveID string
	adapter      string // the delivery's adapter: "github-issues" | "jira"
	via          inbound.Via
}

func (w *taskSpineWriter) inner() *spinewriters.TaskWriter {
	return &spinewriters.TaskWriter{
		Deps:         w.srv.spineWritersDeps(),
		CollectiveID: w.collectiveID,
		Adapter:      w.adapter,
		Via:          w.via,
	}
}

func (w *taskSpineWriter) AppendTaskStub(ctx context.Context, stub task.TaskStub) error {
	return w.inner().AppendTaskStub(ctx, stub)
}

func (w *taskSpineWriter) AmendTaskStub(ctx context.Context, ref contract.ExternalRef, req task.UpdateTaskRequest) error {
	return w.inner().AmendTaskStub(ctx, ref, req)
}

func (w *taskSpineWriter) CloseTaskStub(ctx context.Context, ref contract.ExternalRef, closedBy contract.PartnerRef) error {
	return w.inner().CloseTaskStub(ctx, ref, closedBy)
}
