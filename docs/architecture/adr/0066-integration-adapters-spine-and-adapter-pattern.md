# ADR-0066: Integration adapters — spine-and-adapter pattern for Discussion and Task domains

**Status:** Accepted
**Implementation:** Implemented
**Date:** 2026-05-28
**Supersedes:** —
**Superseded by:** —
**Partially supersedes:** ADR-0050 (§3 "Slack-sync hybrid" — generalised into a framework rather than a Slack-only special case)

## Context

Three domains underlie almost all dev (and dev-adjacent) work:

- **Store** — versioned content. Git, a versioned filesystem, OneDrive, iCloud.
- **Track** — task-shaped work items. Jira, GitHub Issues, Linear, TODO lists.
- **Discuss** — text + media conversation. Forums, Slack, Teams, wikis.

Partners arrive in Collective already living in some combination of these. They are not going to abandon Slack, Jira, or GitHub to use the platform; what they need is for **Collective to integrate with where their work already happens** — surface that work through the unified inbox, RBAC, metering, MCP, and web layers — and to offer a plain in-platform implementation for cases where no external system is in play.

The platform has so far built parts of the Discuss surface as **bespoke features rather than adapter-implemented capabilities**:

- **Forum** (ADR-0050 / 0051 / 0059 — shipped slice 1) is a web-native discussion domain with its own schema (`forums → discussions → discussion_messages`), routes, web templates, and an outbound-only Slack mirror via `services/gateway/slack_mirror.go`. It works, but its design treats Forum as *the* in-platform Discussion implementation, not as one Discussion adapter among many.
- **Slack** is present in two unrelated code paths: `services/notifier/channels/slack.go` (the C7 `ChannelAdapter` for outbound notifications) and `services/gateway/slack_mirror.go` (the ADR-0050 hybrid mirroring forum messages into a Slack thread). Two HTTP clients, two `chat.postMessage` call sites, two opinions on retry / error handling. This was not planned; it's an artifact of two features being designed independently. The `adapters/README.md` already calls the split out as "a deliberate restructure to plan."

Meanwhile the **Track** domain has no presence in Collective at all — no ticket primitive, no Jira/GitHub Issues integration — even though Partners' actual work flows through Track systems daily. And `services/notifier/inbound.go` already pre-shapes a transport-agnostic ingress (`Source: "email" | "slack"`, `X-Collective-Subject-ID` continuity, `processInbound()` that takes a parsed message not raw SMTP) with only one wired transport today (Mailhog email-polling).

ADR-0050 made the right *local* design call — a web-native record with an outbound Slack mirror, optionally bound to a real Slack channel — but it scoped that pattern to a single feature ("Slack-synced forums"). The pattern is more general than that:

1. There is always a **Collective-owned local record (the "spine")** capturing thread identity, scope, RBAC, members, and a per-message stub (who, when, snippet, external-ref, deep-link).
2. **Zero-or-more external adapters bind on top**, syncing bidirectionally.
3. The basic in-platform implementation (Forum for Discuss; a future Tickets for Track) **is** the spine when present, and is **always written** — it serves as Collective's local memory regardless of where the rich conversation is actually happening.

This ADR generalises that pattern into a framework, names the contracts for `DiscussionAdapter` and `TaskAdapter`, sets identity / dedup / write-origin policy, and supersedes the "Slack-sync hybrid is a one-off feature" framing of ADR-0050 §3.

**Store is acknowledged but explicitly out of scope** for this ADR. Integration with Git / filesystem-shaped systems has different semantics (content-addressable, branch-and-merge, large binary handling) and would distort the contract shape if forced into the same interface. A future ADR can address Store with its own pattern.

## Decision

### 2.1 Three-domain framing

Collective treats Discuss and Track as **first-class integration domains**, not features. Each domain has:

- a **contract** (a Go interface) every adapter implementing that domain satisfies;
- a **spine** (the always-on Collective-owned local record) that captures governance-relevant state;
- **zero or more adapters** bound to a given spine record, each syncing to a real external system (or, for the basic implementation, *being* the spine);
- **uniform consumers** — gateway endpoints, notifier fan-out, MCP tools, the web UI — that talk to the contract, not to specific adapters.

| Domain | Contract | Basic impl (= spine) | Adapters in scope |
|---|---|---|---|
| Discuss | `DiscussionAdapter` | **Forum** (existing — wrapped, not rewritten) | Forum, Email, Slack |
| Track   | `TaskAdapter`       | **Tickets** (greenfield)                    | Tickets, GitHub Issues |
| Store   | *(deferred)*        | —                                           | — |

Adding an adapter — Teams, Linear, Jira, Mattermost — means writing a new file with a type that implements the contract and registering it. It must **never** mean another arm in a switch statement. This is the same rule C7's `ChannelAdapter` already enforces for notification delivery.

### 2.2 Spine-and-adapter pattern

For every Discussion or Task there is exactly one **spine record**:

- thread identity (`id`, scope, `collective_id`)
- RBAC + membership (who can read, who can post, agents as first-class participants per ADR-0051)
- a per-message / per-event stub: `who`, `when`, `body_kind` (`full` | `snippet`), `body_or_snippet`, `external_ref` (nullable), `deep_link` (nullable)
- bindings: zero or more `(adapter_type, external_ref, role)` rows linking the spine to external systems

The basic implementation is **not a separate trace store**. Forum's existing `discussion_messages` is the spine when Forum is the basic impl; the same table holds stub rows for messages whose full content lives in a bound external adapter, discriminated by `body_kind`. Tickets gets the same shape on the Track side.

The spine is **always written**. Audit, compliance (FR-Aug2026 track), metering, search, and the unified inbox all read from the spine, and therefore always have something to read regardless of which external system a Partner happens to be working in.

A failed adapter sync is **logged, not fatal** — the spine write succeeds, and the mirror is retried via the outbox (the existing ADR-0030 pipeline). This is the ADR-0050 §3 best-effort-mirror stance generalised.

**Audit invariant** — the spine is append-mostly, never destructive:

- **Edit is non-destructive.** When a message body changes (Slack `message_changed`, Forum edit, Discussion `EditMessage`), the original stub stays; a new revision row is appended with `prev_message_id` pointing at it. The read-side serves the latest revision by default; an audit view serves the chain.
- **Delete is a tombstone.** When a message is deleted (Slack `message_deleted`, Forum delete, Discussion `DeleteMessage`), the stub row remains: `body_or_snippet` is cleared, `deleted_at` and `deleted_by` are set, and the `external_ref` anchor is preserved so a later inbound event about the same external id resolves correctly.
- **Archive doesn't remove anything.** Archiving a thread marks it inactive (no new posts), retained in audit + search projections gated by an `include_archived` flag.

This is non-negotiable for the Aug 2026 compliance track — "I deleted that Slack message so Collective forgot it" cannot be the default behaviour.

### 2.3 Write-origin asymmetry

Writes hit the spine first **when Collective is the origin**:

```
user posts via web / MCP / CLI
  → gateway writes spine row
  → enqueue outbound mirror(s) to bound adapters
  → notifier C7 fan-out for delivery to bound external systems
```

Writes hit the external system first **when an external adapter is the origin** — we don't control them:

```
user types directly in Slack / opens GitHub issue / replies to email
  → external system records the event
  → webhook / poll / events callback hits our inbound ingress
  → adapter package maps external identity → Partner (via the `channels` table, §2.7)
  → adapter writes the spine row as a trace of what happened externally
  → notifier C7 fan-out for delivery to *other* bound external systems
```

Both paths converge — the spine is always written, but in one direction it's the trigger and in the other it's the consequence. This asymmetry must not leak into the contract: callers of the gateway always see "spine-then-mirror"; callers of the inbound webhooks always see "external-then-spine". The contracts model this with separate **drive** (Collective-origin) and **observe** (external-origin) method groups.

### 2.4 `DiscussionAdapter` contract (sketch)

Final shape lands in the contract-formalisation slice (slice 2); this is the intent:

```go
// adapters/discussion/contract.go
type DiscussionAdapter interface {
    // Type returns the discriminator slug ("forum" | "slack" | "email").
    // Used in bindings and dispatch.
    Type() string

    // --- Discovery ---
    // ListContainers returns the adapter's grouping layer
    // (forum | channel | space). Adapters without a container concept
    // (Email) return an empty response.
    ListContainers(ctx context.Context, req ListContainersRequest) (ListContainersResponse, error)

    // --- Drive (Collective-origin) ---
    // Called by the gateway after the spine write succeeds. Implementations
    // create / update the corresponding object in the external system.
    OpenThread   (ctx context.Context, req OpenThreadRequest)    (ExternalRef, error)
    PostMessage  (ctx context.Context, req PostMessageRequest)   (ExternalRef, error)
    EditMessage  (ctx context.Context, req EditMessageRequest)   (ExternalRef, error)
    DeleteMessage(ctx context.Context, req DeleteMessageRequest) error
    ArchiveThread(ctx context.Context, req ArchiveThreadRequest) error

    // --- Observe (external-origin) ---
    // Adapter owns its own ingress (webhook handler, poll loop, events
    // socket). When an external event arrives, the adapter calls back into
    // the SpineWriter to record what happened. The interface declares the
    // ingress so dispatch / startup wiring is uniform.
    StartIngress(ctx context.Context, sw SpineWriter) error
}

type Container struct {
    Adapter    string // "slack" | "forum" | "confluence" | ...
    Ref        string // adapter-meaningful id (e.g. Slack channel id, forum id)
    Name       string // human-readable
    Visibility string // "public" | "private" | "unknown"
    Topic      string // optional
}

// ListContainersRequest / Response — shared by DiscussionAdapter and
// TaskAdapter. Search + pagination are mandatory because real workspaces
// (Slack, GitHub) have hundreds of channels / repos, and ListContainers
// drives the binding-selection UX (per §Consequences).
type ListContainersRequest struct {
    CollectiveID  string
    ActingPartner PartnerRef // whose credentials / enrollment drive visibility

    NameFilter string // optional substring search; case-insensitive
    Visibility string // "" (all) | "public" | "private"

    Cursor   string // opaque continuation token; empty = first page
    PageSize int    // hint, adapter may cap (default 50, max 200)
}

type ListContainersResponse struct {
    Containers []Container
    NextCursor string // empty when no more pages
}

type SpineWriter interface {
    AppendStub        (ctx context.Context, stub SpineStub) error
    AmendStub         (ctx context.Context, ref ExternalRef, newSnippet string, editedAt time.Time, metadata *Metadata) error
    MarkStubDeleted   (ctx context.Context, ref ExternalRef, deletedAt time.Time, deletedBy PartnerRef) error
    ArchiveSpineThread(ctx context.Context, spineID string, archivedAt time.Time, archivedBy PartnerRef) error
}
```

`OpenThreadRequest` / `PostMessageRequest` / `EditMessageRequest` carry `SpineID`, `CollectiveID`, author `PartnerRef`, body, `Metadata` (see §2.6), and a binding target — `ContainerRef` on `OpenThreadRequest` (nullable for container-less adapters like Email), `ExternalRef` on later requests. `ExternalRef` is `{Adapter, ThreadRef, MessageRef}` and is what later messages reply into.

**Adapters declare which lifecycle verbs they actually implement.** Email satisfies `EditMessage` / `DeleteMessage` / `ArchiveThread` trivially by returning `ErrUnsupported` — honest: you cannot unsend an email. The framework treats `ErrUnsupported` as a no-op for adapters where the verb is meaningless; it surfaces as a UX hint ("editing not supported on this adapter") rather than a failure.

**Search and pagination are honour-bound, not optional.** Adapters whose underlying API supports server-side search use it (GitHub repo search, Confluence space search); adapters whose API doesn't (e.g. Slack `conversations.list` returns the whole list) must still honour `NameFilter` and `Cursor` by filtering / slicing after fetch. The policy is an adapter implementation detail; callers see one contract. `ActingPartner` carries the enrolled identity whose credentials drive visibility — adapters with platform-level credentials (a single workspace bot) can ignore it for token selection but still use it for audit.

Forum is wrapped without internal change — it implements the interface by writing to its existing tables (`forums` / `discussions` / `discussion_messages`), and `ListContainers` returns its `forums` rows. `StartIngress` on Forum is a no-op (web / MCP writes already arrive through the gateway, not via an external ingress).

### 2.5 `TaskAdapter` contract (sketch)

Symmetric to Discussion, with a Track-specific verb set:

```go
// adapters/task/contract.go
type TaskAdapter interface {
    Type() string

    // --- Discovery ---
    // ListContainers returns project / repo / team-shaped containers.
    // Request / response shape per §2.4.
    ListContainers(ctx context.Context, req ListContainersRequest) (ListContainersResponse, error)

    // --- Drive ---
    OpenTask     (ctx context.Context, req OpenTaskRequest)      (ExternalRef, error)
    UpdateTask   (ctx context.Context, req UpdateTaskRequest)    (ExternalRef, error)
    CommentOnTask(ctx context.Context, req CommentRequest)       (ExternalRef, error)
    EditComment  (ctx context.Context, req EditCommentRequest)   (ExternalRef, error)
    DeleteComment(ctx context.Context, req DeleteCommentRequest) error
    CloseTask    (ctx context.Context, req CloseTaskRequest)     (ExternalRef, error)

    // --- Observe ---
    StartIngress(ctx context.Context, sw SpineWriter) error
}
```

`OpenTaskRequest` carries `ContainerRef` (required — every Task lives in a project / repo / team) plus `Metadata` (see §2.6) for labels and adapter-specific attributes (Jira priority, GitHub milestone). `UpdateTaskRequest` uses optional-field semantics: nil fields mean "no change", so labels-only updates don't have to ship a title or body.

**Normalised status vocabulary** across adapters: `open` | `in_progress` | `closed`. GitHub maps `open` / `closed` directly; future Jira maps `To Do` / `In Progress` / `Done`; richer vocabularies project the raw value into the spine's `external_status` field — the normalised one drives RBAC, search, and the inbox.

**Archive vs close — deliberate asymmetry with Discussion.** Discussion has `ArchiveThread`; Task has `CloseTask`. They are different verbs because they mean different things: an archived thread is "no more posts but stays visible"; a closed task is "this work is done." Most Track systems collapse "archive" into "close" (or pair "closed" with a hidden flag at the read-side), so the contract follows that convention rather than inventing a third verb most adapters can't satisfy meaningfully.

**Tickets containers are projects.** The basic implementation's container store is the existing `projects` domain from capability #3 (ADR-0045) — no new container table; the schema already fits.

### 2.6 Metadata — labels and adapter-specific attributes

Labels and adapter-specific bag fields (Jira priority, GitHub milestone, Slack pinned, Confluence restrictions) exist on every meaningful adapter but don't warrant dedicated contract verbs. They flow through the existing requests as a shared helper type:

```go
// adapters/contract/metadata.go — used by both Discussion and Task
type Metadata struct {
    Labels     []string          // normalised, projected across adapters
    Attributes map[string]string // adapter-specific bag, opaque to framework
}
```

- **Labels are normalised.** A spine label `"bug"` projects to a GitHub label `bug`, a Jira label `bug`, a Confluence page tag, a Slack reaction `:bug:` (when an adapter chose to map it). The spine keeps a queryable copy in a denormalised `discussion_labels` / `task_labels` table for filter / search; adapters round-trip labels through their native vocabulary.
- **Attributes are opaque.** Adapter-specific richness the framework refuses to model. Stored as a JSONB column on the spine row for read-back and audit; never interpreted by framework code.

**No dedicated metadata verbs.** `Metadata` flows through `Open*` / `Post*` / `Edit*` / `Update*` requests. Updating labels-only on a Task is `UpdateTask(ref, Metadata: &{Labels: [...]}, Title: nil, Body: nil)`. The optional-field pattern keeps verb count low.

**The boundary** — what's metadata, what isn't:

| Lives in `Metadata` | Stays first-class on the spine |
|---|---|
| Labels (normalised) | Members / participants (ADR-0051, ADR-0059) |
| Adapter-specific attributes (priority, milestone, pinned, fix-version, custom fields) | Assignees (people-relations) |
| | Watchers / subscribers (ADR-0059 thread participation) |
| | Mentions (parsed from body; drive notifications) |
| | Status on Task (`open` / `in_progress` / `closed` — verb argument on `UpdateTask`, not metadata) |

People-relations and status carry their own audit / RBAC / notification semantics — they're not metadata. The table makes the cut explicit so future "should this be metadata?" debates have a precedent.

### 2.7 Identity mapping via the existing `channels` table; "what if mapping fails"

The `channels` table already binds `(partner_id, channel_type, address)` — email address per Partner, Slack user id per Partner. This is reused as the identity-mapping table for adapter ingress:

- Slack inbound: `channel_type = 'slack'`, `address = Slack user id` → Partner.
- Email inbound: `channel_type = 'email'`, `address = sender email` → Partner. (Already wired in `services/notifier/inbound.go::LookupSender`.)
- GitHub Issues inbound: a new `channel_type = 'github'`, `address = GitHub login` → Partner.

**Policy when mapping fails** (sender not enrolled in Collective):

| Direction | Policy |
|---|---|
| Inbound to a Discussion in a **public-to-collective** scope | Write the spine stub with `author_partner = NULL`, `author_external = <raw external id>`, `author_status = 'unmapped'`. Surface in the inbox as "external participant @<id>". Do not block the thread. |
| Inbound to a **private / role-gated** Discussion or Task | Reject; record an audit event; do not write the spine stub. Mirrors ADR-0050's stance that governance is not outsourced. |
| Outbound to an external adapter where the *recipient* is unmapped | Adapter-specific: Slack post text without `@mention`; email `To: <stored address>`; GitHub no `assignee`. |

`author_status = 'unmapped'` is a first-class state, not a hack — it allows after-the-fact reconciliation when the external identity is later enrolled.

### 2.8 Echo suppression

When our outbound mirror posts to Slack, Slack's events API will deliver the same message back to our ingress. Without suppression we'd write the stub twice.

Each adapter's outbound returns an `ExternalRef` (`{ThreadRef, MessageRef}`). The adapter records `(external_ref, our_spine_message_id, posted_at)` in a small `adapter_outbound_log` table at the moment of send. The ingress checks this log on every inbound event — a match within the dedup window (default 10 minutes) is dropped silently. The same mechanism handles a `chat.postMessage` retry that succeeds twice (idempotency at the message level).

This is the only piece of bookkeeping that the framework adds *beyond* what the adapters individually need; it lives in the framework so every adapter inherits the same dedup semantics.

### 2.9 "Primary" is a UX hint, not a write-authority claim

A spine may have multiple adapters bound. One can be marked **primary**. What "primary" means is deliberately reduced:

- **Deep-links** in notifications point at the primary adapter (e.g. `slack://…` rather than the Collective web URL when Slack is primary).
- **Inbox preview** prefers the primary adapter's snippet.
- **"Where the rich conversation lives"** for UX copy ("Continue in Slack").

What primary does **not** mean:

- It does not change write ordering. The spine is always written first when Collective is the origin.
- It does not change governance authority. RBAC, metering, audit all read the spine regardless.
- It does not change the inbound-vs-spine relationship. External-origin writes still trace back to the spine identically whether the originating adapter is primary or secondary.

A spine with zero adapters bound is valid (and is the default — every Discussion / Task is born as just-the-spine, possibly bound to other adapters later).

### 2.10 Slicing

Each slice is its own branch + PR + ADR-when-warranted, in this order:

| Slice | Scope | ADR? | Behaviour change |
|---|---|---|---|
| **1** | Unified `adapters/slack/` package: consolidates `services/notifier/channels/slack.go` + `services/gateway/slack_mirror.go` + the deferred Slack inbound ingress (ADR-0050 follow-on) into one package with one HTTP client, one retry / error policy, one signature-verifying webhook handler. Notifier and gateway both consume it. | Yes — `adapters/slack/` package ADR. | None for users. Slack-inbound capability *becomes available* but is gated behind binding configuration. |
| **2** | `DiscussionAdapter` formalised in `adapters/discussion/`. Forum registered as the basic implementation. Gateway routes Discussion verbs through the contract; tests prove the abstraction holds. | Yes — contract ADR. | None — Forum behaviour identical, now via a registered adapter. |
| **3** | Email as a `DiscussionAdapter`. Wraps the existing inbound (`notifier/inbound.go`) and outbound (`notifier/channels/email.go`) under the Discussion contract. First proof the contract handles a genuinely remote-storage adapter. | Yes if non-trivial. | A Partner can start a Discussion as an email thread; replies round-trip to the spine. |
| **4** | `TaskAdapter` contract + greenfield **Tickets** domain (the basic implementation; spine for Track). New schema (`tickets`, `ticket_comments`, `task_bindings`), gateway routes, web surface, MCP verbs, inbox integration, metering. | Yes — Tickets domain ADR + contract ADR. | New first-class Track capability in Collective. |
| **5** | GitHub Issues as a `TaskAdapter`. REST + webhooks, signature verification, identity mapping, bidi sync (issue ↔ ticket, comment ↔ comment, status). | Yes — adapter ADR. | A Partner can bind a Collective ticket to a GitHub issue (or vice versa). |

Each slice is independently shippable. Slices 4 and 5 may interleave with the Phase 4 schedule rather than block on each other; the contract from 4 must land before 5.

## Consequences

- **Forum stays as-is internally.** Slice 2 wraps it, doesn't rewrite it. Existing tests, web template, routes, e2e/33, tutorial/33 all keep working.
- **Two Slack clients become one.** Slice 1 is the cleanup; downstream consumers (notifier delivery loop, gateway forum mirror, future Slack inbound) all go through one package with one set of retry / signature / error policies.
- **A new top-level `adapters/` directory shape emerges**, paralleling `services/`: `adapters/slack/`, `adapters/email/`, `adapters/github-issues/`, `adapters/discussion/` (contract), `adapters/task/` (contract). Today's `adapters/` (which only holds the TermQ MCP adapter README and the misleading inbound/outbound notes) graduates from documentation-only to a real home.
- **The C7 `ChannelAdapter` keeps its role unchanged.** It is the *notification-delivery* contract (one transport, deliver one notification) and is orthogonal to `DiscussionAdapter` / `TaskAdapter` (which model an *integration with another system*'s domain objects). Slack happens to satisfy both — slice 1's unified package implements `ChannelAdapter`, `DiscussionAdapter`, and the inbound ingress, all behind one HTTP client.
- **A new `discussion_bindings` table** (and symmetric `task_bindings`) replaces the inline `forums.slack_channel_id` column. The column is kept for one slice as a back-compat shim, then removed.
- **An `adapter_outbound_log` table** is added for echo suppression. Small, append-only, time-windowed cleanup.
- **`body_kind` discriminator added to `discussion_messages`** so the same table holds both full Forum content and stubs for external-adapter messages.
- **`prev_message_id` / `deleted_at` / `deleted_by` columns added to spine stub tables** to honour the audit invariant (edits append revisions, deletes tombstone). Read-side defaults hide tombstoned + non-latest rows; an `include_deleted` / `include_revisions` projection serves audit views.
- **The Container abstraction is discovery-only.** `ListContainers` lets the UX layer drive binding selection. There are no `Create` / `Delete` / `Rename` container verbs — container management stays in each external system's own admin surface.
- **Forum's existing `forums` table is the Forum adapter's container store**; **Tickets' container store is the existing `projects` domain (ADR-0045)**. No new top-level container table introduced by this ADR.
- **New `discussion_labels` / `task_labels` denormalised tables** for queryable label filtering. The authoritative copy lives in `Metadata.Labels` on the stub / task row; the denormalised tables are projections rebuilt on write.
- **JSONB `attributes` column on spine stub + task rows** for adapter-specific bag fields (Jira priority, GitHub milestone, Slack pinned). Framework never interprets the contents.
- **MCP and web become uniform consumers.** Slice 2 onwards, every Discussion verb the MCP catalogue (ADR-0063) exposes routes through the contract. The same is true for Task verbs after slice 4.
- **Identity mapping reuses the `channels` table.** No new identity model; `author_status = 'unmapped'` is the only new state.
- **ADR-0050 §3 ("Slack-sync hybrid") is generalised, not invalidated.** Forum + outbound Slack mirror keeps working exactly as designed; what changes is that "Slack mirror" stops being a Forum-only mechanism and becomes the default behaviour of any `DiscussionAdapter` binding.
- **Cost: a new abstraction layer.** Risk: the contract is leaky if adapter semantics diverge wildly (e.g. Email has no concept of "channel", Slack has no concept of "issue status"). Mitigation: keep the contract minimal — only verbs every meaningful adapter can satisfy — and push adapter-specific richness into the `external_*` projected fields.

## Alternatives considered

- **Pure peer model — no spine, each adapter owns its own data, Collective just routes.** Rejected: governance (metering, RBAC, attribution, audit) needs an anchor and a queryable read model. Without a spine, every governance question becomes a multi-adapter API fan-out, and audit becomes impossible the moment an external workspace is deleted.

- **Canonical mirror — Collective always stores the full content from every adapter.** Rejected: forces us to store email bodies and GitHub issue text we don't own, multiplies the two-source-of-truth bridge per adapter, and the spine-snippet model gives us all the inbox / search / governance benefits at a fraction of the storage and sync cost.

- **Off-the-shelf integration platform (n8n, Zapier-like, Workato).** Rejected: the parts we'd outsource (event routing, retries, transforms) are the cheap parts; the parts we *cannot* outsource (metered, RBAC'd, attributed agent participation that lives in our engagement substrate) are exactly what those platforms have no concept of. The same argument ADR-0050 made against embedding an OSS forum applies here, one layer up.

- **Per-domain ad-hoc integrations** (Slack-just-for-forums, separate Jira-specific code for tasks, separate GitHub-Issues code for tasks). Rejected: this is essentially what we have today on the Slack side, and the consequence is the two-clients mess this ADR is partly motivated by.

- **Make Forum *the* Discussion implementation; treat external systems only as notification channels, never as discussion peers.** Rejected: contradicts the "meet Partners where they are" intent of ADR-0050 §1, and forecloses the "user is actually typing in Slack" workflow (§2.3) — which is the dominant workflow for most teams.

## References

- ADR-0009 (HTTP/JSON inter-service + MCP-agent-facing)
- ADR-0015 (permission-slug RBAC)
- ADR-0028 (service-to-service trust for inbound channels — the C7 outbound `ChannelAdapter` contract that inspired this pattern)
- ADR-0030 (domain logic + repository seam; outbox pipeline)
- ADR-0037 (services check RBAC via the registry)
- ADR-0038 (inbound call-token dispatch — the seam `processInbound` already routes through)
- ADR-0045 (collaboration workspaces + `projects` domain — the Tickets adapter's container store)
- ADR-0050 (discussion forums domain + Slack-sync hybrid — §3 is the local pattern this ADR generalises; §1–2 keep standing)
- ADR-0051 (agents as first-class forum participants — applies symmetrically to every Discussion adapter)
- ADR-0059 (thread participation feed and mute — spine-level feature, inherits across adapters)
- ADR-0063 (unified MCP tool catalogue — consumes the contracts uniformly)
- `adapters/README.md` — already names the "deliberate restructure" this ADR plans
- `services/notifier/inbound.go` — the transport-decoupled ingress this ADR builds on

