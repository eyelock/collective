// The central party resolver (ADR-0084).
//
// "Who are the parties to this thing?" — answered once, per kind, on PUBLIC ids
// (the id a URL/API exposes, never an internal PK). This generalises the ADR-0074
// party-guard idiom that the Store spine grew per-kind into one place every
// cross-cutting feature can call, in-process (the registry's own handlers) and
// over the internal read (other services — party_internal.go).
//
// Kinds (ADR-0084 §2). Each resolves on the public id verified against the
// gateway-written table it reads (ADR-0037 — the registry reads over the one
// Postgres):
//
//	collaboration  an ask        interactions(outbox_id)         caller_partner + owner_partner
//	project        a project     role_assignments(scope_id)      every project-scoped partner_id
//	review         a thread      review_threads(id)              asker_partner + target_partner
//	consultancy    an engagement consultancy_engagements(id)     provider_partner + client_partner
//	discussion     a thread      discussions(id)                 started_by + distinct partner authors (ADR-0087)
//
// The 'agent' kind is deliberately ABSENT (ADR-0084 §3): an agent binding is
// curation guarded by ownership, not a context with parties. Agent ownership keeps
// its own guard (acl.AgentMeta).
package main

import "context"

// Party kinds the resolver answers for. Exported-as-constants so the CHECK
// constraint, the handler validation, and the resolver stay one vocabulary.
const (
	partyKindCollaboration = "collaboration"
	partyKindProject       = "project"
	partyKindReview        = "review"
	partyKindConsultancy   = "consultancy"
	partyKindDiscussion    = "discussion"
)

// isPartyKind reports whether a context kind has PARTIES (ADR-0084, extended by
// ADR-0087) — the kinds the resolver answers for. 'agent' is NOT a party kind (it
// has an owner, not parties); the party-guarded context read rejects it.
func isPartyKind(kind string) bool {
	switch kind {
	case partyKindCollaboration, partyKindProject, partyKindReview, partyKindConsultancy, partyKindDiscussion:
		return true
	}
	return false
}

// validBindContextKind reports whether a context kind is bindable for a store
// (ADR-0079/0082/0084/0085). Four party kinds plus the two curation kinds —
// 'agent' (runtime grain) and 'skill' (packaging grain) — which are not parties
// and are guarded separately by ownership. 'discussion' is a party kind but NOT
// bindable (ADR-0087): bindability is this vocabulary's own decision. The CHECK
// constraint on store_bindings.context_kind mirrors it.
func validBindContextKind(kind string) bool {
	switch kind {
	case partyKindCollaboration, partyKindProject, partyKindReview, partyKindConsultancy, "agent", "skill":
		return true
	}
	return false
}

// partyResolver answers "who are the parties to this context?" — the one seam the
// registry's guards and the internal read depend on, so both paths share exactly
// one implementation per kind.
type partyResolver interface {
	// Parties returns the partner ids party to (collectiveID, contextKind,
	// contextID). contextID is the PUBLIC id for the kind. found is false when the
	// context does not exist (the caller silent-denies); err is only a real query
	// failure. An unknown kind returns (nil, false, nil) — not an error — so a guard
	// treats it as "admits no one" exactly like an absent context.
	Parties(ctx context.Context, collectiveID, contextKind, contextID string) (parties []string, found bool, err error)
	// IsParty is the membership shorthand most guards want: Parties + contains,
	// without the guard re-implementing the slice scan.
	IsParty(ctx context.Context, collectiveID, contextKind, contextID, partnerID string) (bool, error)
}

// The Postgres-backed resolver (pgxPartyResolver) is the DB seam — its per-kind
// SQL lives in party_store.go (E2E-owned, ADR-0030/0036), proven by chapter 47.
// This file holds the kind vocabulary, the resolver contract, and the pure
// bind/party-kind predicates, which are unit-tested.
