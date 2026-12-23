// external_authors_wrapper.go — resolveScopeAuthors/resolveExternalStarters
// are called from internal/forums (via forumsExternalAuthorsAdapter,
// forums_wrapper.go); taskScopeAdapters is called from internal/tickets (via
// ticketsExternalAuthorsAdapter, tickets_wrapper.go) — both domains not moved
// when this file was first written, both since moved (ADR-0179 Tier 2
// slices 6/8), kept as thin wrappers regardless since package main's
// TaskBinding type still can't be imported by an internal package.
// resolveExternalStarters takes/returns internal/forums' own exported
// DiscussionSummary; the rest still carry package main's own TaskBinding
// types. This file keeps the original *server-method signatures and converts
// to/at the internal packages' narrow mirror types at the boundary, the same
// shape as recognition's Review mirror
// (internal/recognition/recognition.go). scopeAdapters/humanizeAdapter (the
// forum-scoped twins) are gone — forums now calls
// externalauthors.ScopeAdapters/HumanizeAdapter directly, having moved into
// internal/ itself.
package main

import (
	"context"

	"github.com/eyelock/collective/services/gateway/internal/externalauthors"
	"github.com/eyelock/collective/services/gateway/internal/forums"
	"github.com/eyelock/collective/services/gateway/internal/inbound"
)

func (s *server) externalAuthorsDeps() *externalauthors.Deps {
	return &externalauthors.Deps{
		Logger:          s.logger,
		InboundResolver: s.inboundResolver,
	}
}

// resolveScopeAuthors resolves a set of external handles that all belong to
// one scope, trying each adapter bound to that scope (ADR-0135 §2).
func (s *server) resolveScopeAuthors(ctx context.Context, collectiveID string, adapters, addresses []string) map[string]inbound.ResolvedAuthor {
	return s.externalAuthorsDeps().ResolveScopeAuthors(ctx, collectiveID, adapters, addresses)
}

// resolveExternalStarters fills StartedByUsername for discussions whose
// started_by is an unmapped external handle (ADR-0135).
func (s *server) resolveExternalStarters(ctx context.Context, collectiveID string, ds []forums.DiscussionSummary) []forums.DiscussionSummary {
	mirrored := make([]externalauthors.DiscussionSummary, len(ds))
	for i, d := range ds {
		mirrored[i] = externalauthors.DiscussionSummary{
			StartedBy:                d.StartedBy,
			StartedByUsername:        d.StartedByUsername,
			StartedByExternal:        d.StartedByExternal,
			StartedByExternalAdapter: d.StartedByExternalAdapter,
			StartedBySource:          d.StartedBySource,
			ExternalOrigin:           d.ExternalOrigin,
		}
	}
	out := s.externalAuthorsDeps().ResolveExternalStarters(ctx, collectiveID, mirrored)
	for i := range ds {
		ds[i].StartedBy = out[i].StartedBy
		ds[i].StartedByUsername = out[i].StartedByUsername
		ds[i].StartedByExternal = out[i].StartedByExternal
		ds[i].StartedBySource = out[i].StartedBySource
	}
	return ds
}

// taskScopeAdapters is the ticket-scoped twin of forums' (now
// internal/forums-owned) ScopeAdapters call — returns the distinct adapter
// types bound to a ticket's task bindings and the adapter to show on an
// unmapped author's badge (the first/primary binding).
func taskScopeAdapters(bindings []TaskBinding) (adapters []string, badge string) {
	mirrored := make([]externalauthors.TaskBinding, len(bindings))
	for i, b := range bindings {
		mirrored[i] = externalauthors.TaskBinding{AdapterType: b.AdapterType}
	}
	return externalauthors.TaskScopeAdapters(mirrored)
}
