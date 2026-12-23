# ADR-0084: The central party resolver — one answer to "who are the parties?", and reviews/consultancies as bindable Store contexts

**Status:** Accepted
**Implementation:** Partial — slice 1 shipped: the registry-side `partyResolver` (kinds
`collaboration | project | review | consultancy`), the internal read
`GET /v1/internal/contexts/{kind}/{id}/parties` (call-token auth), the Store-binding
guards + the `'review'`/`'consultancy'` CHECK constraint as the first adopter, and the
web Store section + bind controls on review/consultancy details. The old per-kind store
guards (`AskParties`, `IsProjectMemberStore` on `storeStore`) are absorbed and deleted.
Caller migrations (the conversation page's party check, C2 notifier routing) are named
follow-ups, not done here.
**Date:** 2026-06-05
**Builds on:** ADR-0014 (multi-collective tenant isolation — every resolve is
collective-scoped), ADR-0037 (services check authorisation via the registry; the registry
reads the gateway-written projections over the one Postgres), ADR-0073 (one collaboration
primitive — engagements/projects/reviews/consultancies are presets of one thing), ADR-0074
(the party-guard idiom this generalises), ADR-0079 (the Store spine — the first adopter)
**Superseded by:** —

## Context

"Who are the parties to this thing?" is the question every cross-cutting feature asks, and
today it is answered **ad hoc, per kind, per feature**:

- an **ask** resolves its parties from `interactions` (`outbox_id → caller_partner,
  owner_partner`);
- a **project** resolves its members from `role_assignments` (`scope_type='project'`);
- a **review** and a **consultancy** each carry their two humans inside their own gateway
  tables (`review_threads.asker_partner/target_partner`,
  `consultancy_engagements.provider_partner/client_partner`), checked inside their own
  handlers (`callerID != summary.ProviderPartner && callerID != summary.ClientPartner`);
- a **forum** has its own membership notion again.

ADR-0073 made all of these *one collaboration primitive* — but the **authorisation
plumbing never caught up**. So every new feature that needs "the parties" — Store bindings
(ADR-0079), the conversation page, notification routing, exports — re-derives this
cross-table knowledge for itself. The Store spine already shows the cost: `stores.go`'s
`contextAdmits` had to grow a `switch kind` over `project`/`collaboration` calling
`AskParties` and `IsProjectMemberStore` directly, and the context-store read repeated the
same switch. Worse, the re-derivation is **where the bugs live**: a binding written against the
wrong id (an internal PK instead of the public `outbox_id`) is a party-resolution bug
that silently admits no one.

Each re-wiring re-learns two things that should live in one place: (1) **which table** holds
a kind's parties, and (2) **which id** is the public handle for that kind (the id a URL/API
exposes, never an internal PK). Getting either wrong is a security defect, not a cosmetic
one — a too-wide resolve leaks; a too-narrow one denies a real party.

Convergence is overdue: ADR-0073 unified the data model; this unifies the authorization
read over it.

## Decision

### 1. One resolver, in the registry

A single registry-side function answers the question for every kind:

```go
// Parties returns the partner ids party to a context, dispatched by kind. ids are
// PUBLIC ids (the id a URL/API exposes), never internal PKs. found=false means the
// context does not exist (or carries no parties) — the caller silent-denies. Every
// resolve is collective-scoped (ADR-0014).
Parties(ctx context.Context, collectiveID, contextKind, contextID string) (parties []string, found bool, err error)

// IsParty is the membership shorthand most guards want; it is Parties + contains.
IsParty(ctx context.Context, collectiveID, contextKind, contextID, partnerID string) (bool, error)
```

The registry is the right home (ADR-0037): all services already share the one Postgres, the
registry already reads the gateway-written projections, and services already ask the
registry for authorisation decisions. The resolver is exported as the **in-process seam**
the registry's own handlers use (the Store guards call it directly) AND behind an
**internal HTTP read** (§4) for other services.

### 2. Kinds at launch

| Kind | Public id (the `{id}`) | Table | Parties | Public-id verification |
|---|---|---|---|---|
| `collaboration` (an ask) | `interactions.outbox_id` | `interactions` | `caller_partner` + `owner_partner` | the gateway/broker returns `outbox_id` as the interaction handle; `GET /v1/interactions/{id}` and `collaboration_transitions` key on it; `interactions.id` is an internal PK callers never see |
| `project` | `projects.id` (`project_id`) | `role_assignments` (`scope_type='project', scope_id=project_id`) | every `partner_id` assigned a project-scoped role | `project_id` is the id `/v1/projects/{id}` and the web project page use; it is the table PK, exposed directly |
| `review` | `review_threads.id` | `review_threads` | `asker_partner` + `target_partner` | the gateway resolves a thread by `WHERE collective_id=$1 AND id=$2` (`review_store.go`); `/collab/review/{id}` and `/v1/reviews/{id}` use this id; there is no separate public id (the `outbox_id` column is the *opening turn's event*, not the thread handle) |
| `consultancy` | `consultancy_engagements.id` | `consultancy_engagements` | `provider_partner` + `client_partner` | the gateway resolves an engagement by `WHERE collective_id=$1 AND id=$2` (`handlers_consultancy_mgmt.go` → `engagementID := r.PathValue("id")`); `/collab/consultancy/{id}` and `/v1/consultancy/{id}` use this id (the table PK); the `outbox_id` column is the *propose event*, not the engagement handle |

The existing per-kind store logic **moves in**: `storeStore.AskParties` and
`storeStore.IsProjectMemberStore` are **absorbed** into the resolver and **deleted** from
`storeStore` (remove-don't-retire — no dual path for a future agent to mistake). `review`
and `consultancy` are **new** resolution that previously lived only inside gateway handlers
as ad-hoc `callerID == party` comparisons; the resolver is now the one place that knows
their tables and parties.

**Public-id discipline is the load-bearing rule.** Every kind resolves on the id a URL/API
exposes, verified against the actual gateway table — never assumed to be the internal PK,
never assumed *not* to be.

### 3. The `agent` kind stays SEPARATE — it is ownership, not parties

ADR-0082 added `store_bindings.context_kind = 'agent'`, but an agent binding is **curation,
not sharing**: it is owner-private, guarded by **double ownership** (caller owns the agent
AND owns the store), and has **no consumer-facing read** until runtime retrieval exists. An
agent has an *owner*, not *parties*. The party resolver therefore **does not** accept
`kind=agent`, and the context-stores read continues to reject it (as it already does). This
is recorded deliberately: conflating "the agent's owner" with "the context's parties" would
be the wrong generalisation — it would imply a consumer read of an agent's grounding set
that ADR-0082 specifically deferred. Agent ownership keeps its own guard (`acl.AgentMeta`).

### 4. The Store bindings are the first adopter

The binding/read guards in `stores.go` and `store_context.go` call the resolver for every
party-kind context (`contextAdmits` becomes one `resolver.IsParty` call rather than a
hand-rolled `switch` over two kinds). The `store_bindings.context_kind` CHECK constraint
**gains `'review'` and `'consultancy'`** (joining `collaboration | project | agent`), and
the binding handler accepts them. Concretely a store can now bind to a review or a
consultancy and its items become live-readable to that context's two parties.

**Who may bind = a party who also owns the store.** Binding stays owner-gated on the store
(the workspace owner). For a review/consultancy that means **either party may bring their
own crates**: the asker/client and the target/provider each bind stores from their *own*
workspace, and the OTHER party reads them through the party-guarded context read. This is
the natural "everyone brings their crates" shape (ADR-0079) extended to a two-human context
— neither side needs ownership of the other's store, and neither can bind on the other's
behalf.

### 5. An internal read for other services

```
GET /v1/internal/contexts/{kind}/{id}/parties   → {"parties": ["<uuid>", ...]}   (404 when not found)
```

Auth is **call-token only** (ADR-0026/ADR-0032), the same mechanism the gateway's
`POST /v1/internal/dispatch` uses: the caller presents a collective-signed call-token for a
dedicated audience (`collective:internal/parties`); the registry verifies signature +
issuer + audience against the collective JWKS it already caches (the member-token JWKS the
registry primes at boot from `COLLECTIVE_ISSUER`). Fail closed — no valid token, no read.
The registry has **no service-to-service auth precedent of its own today** (its middleware
verifies partner/member JWTs); this endpoint is the registry's first call-token-guarded
read, modelled exactly on the gateway's internal-dispatch guard. Like that endpoint it is
never publicly routable (network isolation is the backstop, ADR-0031 invariant 4).

This gives gateway/notifier/web one front door for "the parties" so they stop hand-rolling
the cross-table knowledge. **This slice does not refactor the existing callers** — the
resolver is the new front door; migrating the hand-rolled checks behind it is a series of
follow-ups (below), each independently testable, rather than a big-bang rewrite that would
touch every service at once.

## Consequences

- **New cross-cutting features call one function.** Anything that needs "the parties" — a
  future conversation-page guard, notification fan-out, an export's recipient list, a
  read-side stream lens — asks the resolver (in-process for the registry, over the internal
  read for everyone else). It learns neither the table nor the public-id rule per feature.
- **Per-kind logic changes happen in ONE place.** Add a kind (a forum; a future
  collaboration preset) by adding one resolver branch + one CHECK-constraint value + one
  public-id verification. Change how a kind's parties are derived (e.g. projects gain a
  guest role) by changing one query.
- **Named follow-up migrations** (the resolver is the front door; these callers still
  hand-roll and should move behind it, each its own slice):
  - `services/web/handlers_conversation.go` (the conversation page's `owner_partner ==
    sess.PartnerID` party check) and `services/web/collab_detail.go` (the per-kind
    `target_partner`/`asker_partner == PartnerID` comparisons) → call the internal read.
  - `services/notifier/expiry.go` + `services/notifier/sla.go` (`slaBreachParties` derives
    provider/client for C2 SLA routing from the engagement row) → resolve via the parties
    read so routing shares one source of truth.
  - the gateway's caller-is-party guards in `consultancy.go`,
    `handlers_consultancy_mgmt.go`, and `reviews.go` (`callerID != provider && callerID !=
    client`, etc.). These run at the partner-JWT boundary (the gateway authenticates the
    caller), so they are a softer target than the cross-table reads — but they are still
    per-kind party knowledge that should read from the resolver once it is the canonical
    source. Enumerated honestly: moving them is value, not urgency.
  - any future `grep` that finds a new hand-rolled party derivation — the standing rule is
    "resolve, don't re-derive."
- **The wrong-id class of bug is closed at the source.** One verified public-id-per-kind
  table means a binding (or any party read) can no longer be written against the wrong id in
  one feature while being right in another.
- **A network hop for cross-service reads.** The internal read adds a registry round-trip
  where a service previously hit its own table. Acceptable: the registry is already the
  authorisation oracle (ADR-0037), the read is a single indexed lookup, and correctness
  beats the saved hop. In-process callers (the registry's own handlers) pay nothing.

## Alternatives considered

- **Keep it ad hoc** (status quo) — rejected. The recurring toll is real (every
  cross-cutting feature re-wires it) and the recurring *bug risk* is real (an
  internal-vs-public-id mix-up is a party-resolution bug). ADR-0073 unified the model
  precisely so we would stop paying this; not unifying the authorization read leaves the
  promise half-kept.
- **Resolve in each service** (a shared library each service links, hitting its own DB
  handle) — rejected. It puts N copies of the cross-table + public-id knowledge in N
  service binaries; a kind change (or a public-id correction) must then land in every copy
  in lockstep, which is exactly the lockstep ADR-0037 centralises away. The registry already
  owns this read; the resolver belongs with it, exposed once in-process and once over HTTP.
- **A new `parties` projection table** (denormalise every context's parties into one table,
  maintained by the logger) — rejected for now. It trades a join for a write-path
  projection to keep current across four source tables, i.e. a fourth thing to get wrong,
  for a read that is already a single indexed lookup per kind. Revisit only if a
  cross-kind parties *query* (give me every context partner X is party to) becomes a hot
  path — the resolver's interface does not preclude backing it with such a table later.
