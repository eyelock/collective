# ADR-0087: Tickets-domain authorization — the anchor decides the gate

**Status:** Accepted
**Implementation:** Shipped with this ADR
**Date:** 2026-06-06
**Builds on:** ADR-0072 (one Tasks domain, draft→ticket lifecycle), ADR-0073 (tasks anchor to projects, source collaborations, or stand alone), ADR-0074 (party-guard idiom + owner step-in), ADR-0084 (central party resolver + internal parties read), ADR-0086 (unified integration instances + the lender rule), ADR-0015/0037 (RBAC decisions live in the registry), ADR-0014 (tenant isolation)

## Context

The 2026-06-06 authorization audit found the gateway's Tickets domain guarded by
authentication and tenant scoping alone. Any collective member could mutate any
task: list returned the whole collective's tickets, create/update/comment/
promote/close checked nothing beyond a valid JWT, and the comment on the promote
handler claimed it "mirrors the close handler's RBAC" when neither had any. Task
external-bindings (bind/unbind a ticket to Slack/GitHub/email) were equally
unguarded — any member could attach or strip another member's mirrors.

Every neighbouring domain already has a model to borrow from: projects gate on
project-scoped permission slugs (ADR-0045), the Store spine guards context reads
on party membership (ADR-0074/0084), and forum bindings just gained the lender
rule (ADR-0086). What was missing is the rule that says **which** of those
models applies to a given task.

## Decision

### 1. The anchor decides the gate

A task has exactly one anchor (ADR-0072/0073): a project (`project_id`), a
source collaboration (`source_kind`/`source_id`), or neither (standalone).
Authorization derives from the anchor — no new permission slugs, no new tables:

| Anchor | See | Create / update / comment / close / promote |
|---|---|---|
| project | `project:read` at project scope | `project:contribute` at project scope |
| source (review / consultancy / discussion) | party to the source (ADR-0084) | party to the source |
| standalone | author or assignee | author or assignee |

**Project-anchored.** Checked via the registry's RBAC decision endpoint
(`GET /v1/permissions/check`) through the gateway's `permissionChecker` seam —
the caller's verified JWT is forwarded; the gateway never decides from local
role SQL (ADR-0015/0037). `project:contribute` covers **all** task mutations
including close and promote: the permission catalog defines it as "create and
update tasks and deliverables in a project", and an owner-only close/promote
gate would block exactly the members doing the work. Promotion is a task-level
commitment (ADR-0072 §1), not project metadata — `project:edit_meta` stays out
of the task path. The write right implies visibility: `project:contribute`
also satisfies the see gate, so a custom contribute-only grant can never
change a task it cannot read (`project.member` holds both anyway).

**Source-anchored.** The caller must be a party to the source collaboration,
answered by the central party resolver (ADR-0084) over the internal parties
read (`GET /v1/internal/contexts/{kind}/{id}/parties`). The gateway mints a
call-token for the `collective:internal/parties` audience with its collective
signer — the ADR-0032/0038 service-to-service pattern, and the first live
caller of the internal read. Per-kind party SQL is **not** re-implemented in
the gateway.

**Standalone.** Visibility and mutation are scoped to the task's author and
assignee. This is **identity, not a permission**: a standalone task is a
reflexive collaboration (ADR-0073) — its party set IS author + assignee. There
is no scope at which a permission slug could be granted that wouldn't either
over-expose (a collective-scoped slug admits every member — precisely the
audit's bug) or rebuild per-task ACLs for the lightest-weight item on the
platform. An agent assignee admits its **owner** (the ADR-0074 owner step-in
idiom): agents are not parties (ADR-0084 §3), their owners answer for them.

### 2. The resolver gains the `discussion` kind

Tasks may be spawned from discussions (ADR-0073), but the ADR-0084 resolver
vocabulary stopped at collaboration/project/review/consultancy. Rather than
hand-rolling discussion SQL in the gateway, the **central** resolver grows the
kind:

| Kind | Table (public id) | Parties |
|---|---|---|
| discussion | `discussions(id)` | `started_by` + every distinct partner author of its messages |

Agent-authored and unmapped-external messages confer no party-ness — an agent
acts for an owner who can post once to become a party themselves, and external
authors have no partner identity to admit. `validBindContextKind` is unchanged:
`discussion` is a party kind, not a store-bindable kind (ADR-0084/0085 own that
vocabulary).

### 3. Visibility = identity ∪ anchor; mutation = anchor

The author and the assignee always **see** their task, whatever the anchor —
you filed it, or it is your work. Mutation of an anchored task goes through the
anchor's gate alone: a project task is governed by the project, a source task
by the source's parties. Standalone tasks collapse the two rules (the anchor
is the identity pair).

Moving a task **into** a project — `project_id` at create, or a PATCH that sets
it — additionally requires `project:contribute` at the **target** project.
Detaching requires only write on the current anchor.

Deny shape: a task the caller cannot see is a **404** (silent denial — never a
403 that confirms existence, the ADR-0084 shape). A task the caller can see but
not write is a **403** with a human reason; permission slugs never appear in
user-facing copy.

### 4. List filtering is a post-filter over memoised anchor checks

`GET /v1/tickets` keeps its tenant-scoped SQL (ADR-0014) and the handler
filters the rows to the caller's visible set: authored ∪ assigned (directly or
via an owned agent) ∪ project tasks where the caller holds `project:read` ∪
source tasks whose party set admits the caller. Checks are memoised per request
— one registry decision per **distinct** project, one parties read per
**distinct** source — so a list costs a handful of internal calls, not N.

SQL composition was considered and rejected: the visible set is defined by RBAC
decisions and party sets the **registry** owns; composing them into gateway SQL
would re-implement role and party resolution locally — the exact drift pattern
the audit flagged. If list latency ever demands it, the escape hatch is a
batched decision read on the registry, not local SQL.

### 5. Task bindings are ticket writes, plus the lender rule

Binding or unbinding a ticket to an external adapter changes how that ticket
is mirrored — it **is** a write to the ticket, and takes the same check as
update. Reading a ticket's bindings takes visibility. On top of the write
check, the ADR-0086 lender rule applies, mirroring discussion bindings: a
**partner-owned** integration instance binds only when the caller owns the
instance (credentials a resource-writer can't control must never carry the
mirror); a **collective-owned** instance needs only the ticket-write right.

### 6. The promote comment is corrected

`handlePromoteTicket` claimed to mirror "the close handler's RBAC" when neither
handler checked anything. The comment now describes the real gate (§1). Audit
trails must be able to trust code comments about authorization; an inaccurate
claim misleads them.

## Consequences

- The web tier needs no changes: it calls the gateway with the signed-in
  partner's own JWT, so list filtering and the new denials flow through.
- Webhook ingestion (inbound Slack/GitHub mirrors) writes through the task
  adapter and stores directly, not these handlers — external echo paths keep
  working without a caller identity.
- The internal parties read gains its first live caller; the gateway client it
  introduces is the consolidation target for the hand-rolled party guards the
  audit listed as P1.5 (a follow-up).
- E2E chapter 44 grows an authorization section (non-member denied on a project
  task, review party admitted on a source task, stranger silently denied, list
  filtering asserted) — it doubles as the end-to-end proof of the resolver's
  new `discussion` kind and of the internal read under a gateway-minted
  call-token.
- A registry decision per distinct project and a parties read per distinct
  source ride every ticket list; acceptable at current scale, with a batched
  registry read as the documented escape hatch.
