# ADR-0089: Gateway party-guards ride the central resolver

**Status:** Accepted
**Implementation:** Shipped with this ADR
**Date:** 2026-06-06
**Builds on:** ADR-0084 (the central party resolver; named the gateway guards as follow-up callers), ADR-0087 (the gateway's `partyChecker` seam + call-token client), ADR-0074 (owner step-in; the party-guard idiom)

## Context

The gateway answered "is the caller a party to this thing?" in five places with
correct but hand-rolled logic: `callerIsRungParty` (transitions read, per-kind
switch over three tables), and inline asker/owner/provider/client comparisons
in the interaction read, the conversation read, review turn/resolve, and
consultancy turn/transition/get. ADR-0084 built the one resolver precisely so
party semantics can't drift per call site, and the audit (P1.5) listed these
as the consolidation backlog. ADR-0087 already gave the gateway the transport:
`s.parties.IsParty` over the internal parties read.

## Decision

### 1. Party-membership clauses move to `s.parties.IsParty`

| Site | Resolver kind / public id |
|---|---|
| transitions read (`callerIsRungParty` — **deleted**) | rung kind word mapped: `ask`→`collaboration` (outbox id); `review`, `consultancy` pass through |
| interaction read | `collaboration` / outbox id |
| conversation read | `collaboration` / the FIRST turn's outbox id — a conversation is one (asker, owner) pair across its turns; the resolver deliberately has no conversation kind |
| review turn + resolve | `review` / thread id |
| consultancy turn + accept/decline/resolve + get | `consultancy` / engagement id |

Deny shapes are unchanged: non-party reads stay silent (404 / empty list —
NFR10), non-party writes keep their existing 403 copy. The row loads at these
sites **stay** — they feed orthogonal needs (status conflicts, agent
confused-deputy checks, other-party notification routing); only the membership
decision moved. No behavior change is intended; e2e chapters 13/30/44/45/46
are the regression net.

### 2. What deliberately stays hand-rolled

- **Questions** (get + answer): the resolver has no `question` kind —
  a question is a notification-driven projection pair, not a collaboration
  context (ADR-0084 §2 chose its kinds deliberately). The get keeps its
  asker/target comparison; the answer gate is target-ONLY — asymmetric, so not
  party membership at all.
- **Owner step-in** on review-open from an ask (ADR-0074): the switch must know
  *which* party the caller is to route the thread's target — membership alone
  is insufficient. It stays as the documented ownership/step-in check.
- **Role gates**: consultancy accept/decline are client-only — a business rule
  layered above party membership; it stays after the moved party check.
- **Agent-owner gate** on consultancy propose: curation guarded by ownership,
  explicitly outside the resolver (ADR-0084 §3).

### 3. Cost accepted: one internal read per guarded request

Each moved guard is now an HTTP hop to the registry (call-token minted per
read, ADR-0087's client). These are human-paced actions and single-row reads;
the alternative — an in-gateway IsParty over the same tables — would
re-duplicate exactly the per-kind SQL this ADR deletes. If a hot path ever
emerges, the escape hatch is batching on the registry, not local SQL.

## Consequences

- One definition of "party" serves registry guards, Store context reads, the
  tickets domain (ADR-0087), and now every gateway collaboration guard; a
  future change to party semantics lands in `party_store.go` once.
- `callerIsRungParty` and its per-kind switch are gone (remove-don't-retire).
- Handler unit tests fake the `partyChecker` seam (mirroring the pairs their
  store fakes declare), so guard tests read the same as before.
- Of ADR-0084's named follow-up callers, the gateway guards are done; the C2
  notifier routing and web conversation-page check remain open.
