# ADR-0135 — External identities resolve at read time, per-integration where the adapter is workspace-local

**Status:** Accepted
**Implementation:** Implemented — inbound resolve + outbound mirror + per-integration links (PRs #355/#357/#367). Multi-workspace and the link-management UI remain deferred.
**Date:** 2026-06-26
**Builds on:** ADR-0066 (spine-and-adapter inbound path; `author_external` for unmapped authors), ADR-0122 (`identity_links` — the inbound external→member map), ADR-0114 (inbound discussion-open), ADR-0050 (forums)
**Amends:** ADR-0066 (the Slack mirror contract gains author identity outbound), ADR-0122 (`identity_links` gains optional per-integration scope), ADR-0114 (its "preserve external authorship" claim becomes real instead of collapsing to the forum owner)
**Relates:** ADR-0048 (collective-issued member identities), ADR-0072/0073 (unified tasks/collaboration — the render surface), ADR-0046/0053 (goose migrations)
**Note:** An earlier "source-on-row" design is **dropped** — see §2.

---

## Context

External identity reconciliation happens **once, at write time** and **in one direction**. The map exists (`identity_links`, ADR-0122) but almost nothing reads it at render time, and nothing reads it for outbound at all. Two symptoms, same root:

**Inbound — linking an identity does nothing, and `started_by` lies.**
When an inbound Slack/GitHub message has no `identity_links` mapping, the spine stores the raw handle in `author_external` (ADR-0066). If the member links that handle *later* (Settings → External identities), existing rows still render `U0000000001 · external` — the render query joins only `author_partner → username`; there is no read-time lookup of `author_external` and no backfill. Worse, when an unmapped inbound message *opens* a discussion (ADR-0114), `started_by` (a `NOT NULL` FK) falls back to the **forum owner** (`spine_writers.go:170`, `else f.CreatedBy`) — so every unmapped inbound thread shows as *started by* the forum owner. Same pattern covers ticket comments (inbound GitHub-issue comments).

**Outbound — the mirror is anonymous.**
When Collective mirrors a discussion message into Slack, the adapter posts only `channel` + `text` as the bare bot identity, so everything shows as "collective APP" with no indication of who said it — even though the author is known in the spine (`discussion_messages.author_partner`/`author_agent`) and the member may already have a linked Slack identity in that workspace.

**The structural unlock.** A thread's binding (`discussion_bindings`, and the task binding for tickets) already records `adapter_type` + `partner_integration_id` — the specific workspace a thread syncs with. So the "which workspace" context is available at read time *without* stamping a source column on every message row.

**The directional asymmetry.** A Slack user ID is workspace-local. **Inbound** you receive the address and find the member — the address is already workspace-native, so per-adapter `identity_links (collective, adapter, address)` is sufficient. **Outbound** you start from the member and a *target* workspace and must find their address *in that workspace* — which requires the integration on the identity row. Per-integration scoping is therefore an **outbound** requirement, not an inbound one.

## Decision

One read-time resolver. Inbound keys per-adapter and derives workspace from the binding (no schema change to `identity_links`, no source-on-row). Outbound adds per-integration scope to `identity_links` and threads author identity into the Slack mirror.

### 1. The shared resolver (gateway — the single place resolution lives)

```go
// ExternalAuthorRef identifies an unmapped external author to resolve.
type ExternalAuthorRef struct {
    Adapter string // "slack" | "github" — derived from the scope's BINDING, not stored on the row
    Address string // raw external handle, e.g. "U0000000001"
}
type ResolvedAuthor struct {
    Mapped      bool
    PartnerID   string
    Username    string
    DisplayName string
}
// Batch-resolves refs → members for one collective in a SINGLE query against
// identity_links. Unmapped refs come back Mapped=false.
ResolveExternalAuthors(ctx context.Context, collectiveID string,
    refs []ExternalAuthorRef) (map[ExternalAuthorRef]ResolvedAuthor, error)
```

A view gathers every unmapped `(adapter, address)` in its result set, resolves them in one pass, and merges. This function is the only code that knows the `identity_links` shape; everything else calls it. The **specific-workspace badge** ("Slack · Acme") is *not* produced by the resolver — it comes from the scope binding's `partner_integration_id → integration name`, threaded into the view separately.

### 2. Inbound — read-time resolution, zero `identity_links` change, no source-on-row

View builders collect unmapped refs (adapter derived from the scope's binding), resolve once, merge.

**Amended 2026-12-21 (ADR-0093 decision 1):** one thing is now stored on the row. Each inbound comment, discussion message and discussion records what it arrived through (`inbound_integration_id`, `inbound_personal`, `inbound_owner_id`; comments also `inbound_adapter`), with no foreign key, so the record survives a rebind and the integration's deletion. A handle on a row that arrived through a personal integration resolves only to that integration's owner, at write time and on every read.

Wired at:

| Site | file:func |
|---|---|
| Forum messages | `services/gateway/forum_store.go:362` — `pgxForumStore.ListMessages` |
| Discussion `started_by` | `services/gateway/forum_store.go:264` — `pgxForumStore.GetDiscussion` |
| Ticket comments | `services/gateway/ticket_store.go:489` — `pgxTicketStore.ListComments` |

Web render-consumers receive the already-resolved `author_username` and only add the source badge (no resolver call): `discussion_detail.html:18-26`, `collab_detail.go ~:295-302` and `~:418-423` (the `firstNonEmpty(author_username, author_agent_name, author_external)` mapping) + the badge in `collab.html`, `forum_detail.html` "Started by" + the discussion list.

**Why no source-on-row for the adapter** (the dropped draft design): the binding already carries adapter + integration. Accepted trades:
- *Multi-adapter binding on one scope* — `UNIQUE(scope_type, scope_id, adapter_type)` permits a discussion bound to both slack and github, so a handle's adapter is ambiguous. **Mitigation:** resolve the handle against *all* the scope's bindings' adapters; addresses are adapter-namespaced → ≤1 matches.
- *Binding deleted/repointed after the message arrived* — read-time derivation may lose the precise workspace badge (resolution itself still works). Low likelihood; source-on-row would have been immune — the trade we accept for the simpler schema.
- *No binding on a scope that has `author_external`* (defensive, shouldn't occur) — fall back to trying all adapters, else render the raw handle.

### 3. `started_by` preserves the external starter (the one inbound schema change)

- `discussions`: ADD `started_by_external TEXT`, `started_by_external_adapter TEXT` (optional `started_by_external_integration_id UUID` for the badge — derivable from the binding).
- `started_by` → **NULLABLE** (currently `NOT NULL`, baseline:848; composite FK `(collective_id, started_by)→partners` from `20260529123242` — a nullable composite FK is fine, NULLs don't enforce).
- CHECK: exactly one of (`started_by`, `started_by_external`) is non-null — mirrors `discussion_messages_one_author`.
- Write path: `spine_writers.go:135 openDiscussionFromInbound` — when `ResolvePartnerByChannel` returns `""`, write `started_by_external` (+ adapter `= w.channelType`) instead of `f.CreatedBy`.
- goose migration (ADR-0046/0053; never edit baseline).
- Blast radius (readers assuming non-null `started_by`): `collab.go`/`collab_context.go` `FromMe`, the "started by" renders, the `GetDiscussion` scan.

### 4. Outbound — per-integration identity + post-as-them

- `identity_links`: ADD `integration_id UUID NULL REFERENCES integrations(id)`; UNIQUE becomes `(collective_id, adapter, address, integration_id)` (NULL `integration_id` for non-workspace adapters like email — `NULLS NOT DISTINCT` or a partial unique to keep the email path single-row).
- **Reverse resolver:** given (member, target integration), return the member's address in that workspace.
- Slack adapter `client.Post` gains optional `username` / `icon_url` (requires the Slack app's `chat:write.customize` scope).
- Mirror path threads author identity through: `forums.go mirrorToSlack` / `binding_fanout.go mirrorDiscussionToSlack` (today they carry `body` only).
- **Rendering** (when the author resolves to a verified Slack identity):
  - **Labelled** (ship first) — `username = "Alex (Collective)"` / `"Sam's Assistant (Collective)"` + Collective icon, now *verified-backed*. No new read scopes.
  - **Native** (fast-follow) — the member's **real Slack display name + avatar** via `users.info` (new `users:read` scope, cached). Fulfils the literal "post with the Person's username" ask. Still carries the APP badge (honestly the bot wearing their name).
  - **@mention rejected as the default** — `<@U…>` links to the real profile but *pings the author every time their own message mirrors out*; attribution, not addressing.
  - Unmapped authors always get the Labelled fallback.
- **UI:** the "Link identity" form gains workspace/integration selection for `slack` type — auto-bind when the collective has one Slack integration, ask when several.

### 5. Apply at every site

`ResolveExternalAuthors` is called by forum `ListMessages`, the discussion `started_by` read, and ticket `ListComments`. Each becomes: build rows → collect unmapped refs (adapter from binding) → resolve once → merge. The reverse resolver is called by the outbound mirror path.

## Consequences

- **Retroactive by construction.** Linking an identity fixes every past and future render from that handle, with no backfill job.
- **One chokepoint.** Resolution logic exists once; a future Jira/email adapter calls the same function.
- **Inbound ships with zero `identity_links` change** — the simplification the binding-derived source buys us. Only `discussions.started_by` goes nullable.
- **Outbound drags ADR-0122 routing granularity.** `identity_links` gaining `integration_id` must not break notification-routing reads, which key on `(collective, adapter, address) → recipient`. Adding `integration_id` as nullable keeps existing routing reads valid; verify the routing fanout reads explicitly in Slice 2.
- **Write-time stamping stays.** `ResolvePartnerByChannel` still stamps `author_partner` at ingest; the read-time path is the safety net for the unmapped/late-linked case.
- **Cost.** One extra batched query per view that has unmapped authors; none when every author was mapped at write time.
- **Two slices / two PRs.** Slice 1 (inbound) carries this ADR and fixes the inbound `external`-pill / `started_by` misattribution. Slice 2 (outbound) fixes the anonymous "collective APP" Slack mirror. Slice 2 depends on Slice 1's resolver only conceptually; mechanically they're independent.

## Implementation plan

**Slice 1 — inbound** (this ADR rides it):
1. `ResolveExternalAuthors` resolver + its single batched query.
2. goose migration: `discussions.started_by` nullable + `started_by_external`/`_adapter` + one-of CHECK. (`started_by_external_integration_id` is badge-only and derivable from the binding — deferred with the workspace-name badge polish.)
3. `openDiscussionFromInbound` writes `started_by_external` when unmapped.
4. Wire the 3 gateway read sites; thread the binding-derived adapter + the integration-name badge into the views.
5. Web: render resolved author + source badge at the listed templates/handlers.
6. E2E double + tutorial touch for inbound attribution.

**Slice 2 — outbound:**
1. `identity_links.integration_id` migration + reverse resolver.
2. `client.Post` username/icon + `chat:write.customize` scope; thread author identity through the mirror path; Labelled rendering.
3. "Link identity" UI gains workspace selection.
4. Native rendering (`users.info` + `users:read`) as a follow-up commit/PR.
