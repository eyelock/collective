// Package externalauthors implements read-time resolution of unmapped
// external authors to members, plus the source badge for those that stay
// unmapped (ADR-0135; extracted ADR-0179 Tier 2 slice).
//
// Messages and comments store the raw external handle (author_external) but
// not its adapter; the adapter is derived from the scope's binding.
// started_by stores its own adapter on the row (the inbound write path knew
// it). Either way, resolution runs through the single chokepoint,
// ResolveExternalAuthors.
//
// DiscussionBinding/TaskBinding/DiscussionSummary are narrow mirrors of
// package main's discussion_bindings/task_bindings row projections and the
// forums domain's DiscussionSummary (binding_store.go, forums.go — the
// `forums`/`bindings` domains, not yet extracted per ADR-0179's ordering) —
// narrowed to just the fields these functions touch. package main's call
// sites (handlers_forums.go, handlers_tickets.go) keep their own full types;
// a thin wrapper in package main (external_authors_wrapper.go) converts at
// the boundary, the same shape as recognition's Review mirror
// (internal/recognition/recognition.go).
package externalauthors

import (
	"context"
	"log/slog"

	"github.com/eyelock/collective/services/gateway/internal/inbound"
	"github.com/eyelock/collective/services/gateway/internal/spinewriters"
)

// DiscussionBinding is the narrow shape ScopeAdapters needs from a
// discussion_bindings row — just the adapter type.
type DiscussionBinding struct {
	AdapterType string
}

// TaskBinding is the narrow shape TaskScopeAdapters needs from a
// task_bindings row — just the adapter type.
type TaskBinding struct {
	AdapterType string
}

// DiscussionSummary is the narrow shape ResolveExternalStarters needs from a
// discussion thread's read projection — just the started-by fields it reads
// and mutates.
type DiscussionSummary struct {
	StartedBy                string
	StartedByUsername        string
	StartedByExternal        string
	StartedByExternalAdapter string
	StartedBySource          string
	ExternalOrigin           inbound.Origin
}

// Deps holds exactly the dependencies the external-author resolution
// functions need.
type Deps struct {
	Logger *slog.Logger
	// InboundResolver looks up Partner mappings for external handles — owned
	// by the spinewriters domain (moved in the prior Tier 2 slice), reused
	// directly here since it's already an exported interface.
	InboundResolver spinewriters.InboundResolver
}

// HumanizeAdapter maps an adapter slug to the label shown on the "external"
// source badge.
func HumanizeAdapter(adapter string) string {
	switch adapter {
	case "slack":
		return "Slack"
	case "github", "github-issues":
		return "GitHub"
	case "email":
		return "Email"
	case "":
		return "external"
	default:
		return adapter
	}
}

// ScopeAdapters returns the distinct adapter types bound to a discussion
// scope and the adapter to show on an unmapped author's badge (the
// first/primary binding).
func ScopeAdapters(bindings []DiscussionBinding) (adapters []string, badge string) {
	seen := map[string]bool{}
	for _, b := range bindings {
		if b.AdapterType == "" || seen[b.AdapterType] {
			continue
		}
		seen[b.AdapterType] = true
		adapters = append(adapters, b.AdapterType)
		if badge == "" {
			badge = b.AdapterType
		}
	}
	return adapters, badge
}

// TaskScopeAdapters is ScopeAdapters for a ticket's task bindings.
func TaskScopeAdapters(bindings []TaskBinding) (adapters []string, badge string) {
	seen := map[string]bool{}
	for _, b := range bindings {
		if b.AdapterType == "" || seen[b.AdapterType] {
			continue
		}
		seen[b.AdapterType] = true
		adapters = append(adapters, b.AdapterType)
		if badge == "" {
			badge = b.AdapterType
		}
	}
	return adapters, badge
}

// ResolveScopeAuthors resolves a set of external handles that all belong to
// one scope, trying each adapter bound to that scope. External addresses are
// adapter-namespaced, so at most one adapter resolves a given handle
// (ADR-0135 §2 multi-adapter mitigation). Returns address → member for the
// handles that resolved. A resolution error is logged and degrades to "all
// unmapped".
func (d *Deps) ResolveScopeAuthors(ctx context.Context, collectiveID string, adapters, addresses []string) map[string]inbound.ResolvedAuthor {
	resolved := map[string]inbound.ResolvedAuthor{}
	if d.InboundResolver == nil || len(adapters) == 0 || len(addresses) == 0 {
		return resolved
	}
	refs := make([]inbound.ExternalAuthorRef, 0, len(adapters)*len(addresses))
	for _, ad := range adapters {
		for _, addr := range addresses {
			if addr == "" {
				continue
			}
			refs = append(refs, inbound.ExternalAuthorRef{Adapter: inbound.IdentityAdapter(ad), Address: addr})
		}
	}
	hits, err := d.InboundResolver.ResolveExternalAuthors(ctx, collectiveID, refs)
	if err != nil {
		d.Logger.Warn("external author resolution failed", "err", err)
		return resolved
	}
	for ref, ra := range hits {
		if _, ok := resolved[ref.Address]; !ok {
			resolved[ref.Address] = ra
		}
	}
	return resolved
}

// ResolveExternalStarters fills StartedByUsername for discussions whose
// started_by is an unmapped external handle, resolving each row's
// (StartedByExternalAdapter, StartedByExternal) through the chokepoint. A
// resolved starter renders as the member (StartedByExternal cleared); an
// unresolved one keeps the handle and gets a source badge. Mutates and
// returns the slice. ADR-0135.
func (d *Deps) ResolveExternalStarters(ctx context.Context, collectiveID string, ds []DiscussionSummary) []DiscussionSummary {
	if d.InboundResolver == nil {
		return ds
	}
	refs := []inbound.ExternalAuthorRef{}
	for _, row := range ds {
		if row.StartedByExternal != "" && row.StartedByExternalAdapter != "" {
			refs = append(refs, inbound.ExternalAuthorRef{Adapter: inbound.IdentityAdapter(row.StartedByExternalAdapter), Address: row.StartedByExternal})
		}
	}
	if len(refs) == 0 {
		return ds
	}
	hits, err := d.InboundResolver.ResolveExternalAuthors(ctx, collectiveID, refs)
	if err != nil {
		d.Logger.Warn("started-by resolution failed", "err", err)
		return ds
	}
	for i := range ds {
		row := &ds[i]
		if row.StartedByExternal == "" {
			continue
		}
		ref := inbound.ExternalAuthorRef{Adapter: inbound.IdentityAdapter(row.StartedByExternalAdapter), Address: row.StartedByExternal}
		if ra, ok := hits[ref]; ok && row.ExternalOrigin.MayMap(ra.PartnerID) {
			row.StartedBy = ra.PartnerID
			row.StartedByUsername = ra.Username
			row.StartedByExternal = ""
		} else {
			row.StartedBySource = HumanizeAdapter(row.StartedByExternalAdapter)
		}
	}
	return ds
}
