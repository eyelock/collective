# ADR-0070: Partner-level integration credentials + context-scoped binding ownership

**Status:** Accepted
**Superseded-by:** ADR-0086 (the two-table credential storage; binding-ownership semantics stand)
**Implementation:** Implemented
**Date:** 2026-05-29
**Supersedes:** —
**Partially supersedes:** ADR-0066 §2.9 (credential model — the "one integration per adapter per collective" assumption is replaced)

## Context

ADR-0066 shipped the spine-and-adapter pattern with a `collective_integrations` table that
stores one credential set per adapter type per collective (`UNIQUE (collective_id, adapter_type)`).
This was a deliberate simplification — it shipped the framework before the real credential model
was clear.

The real world breaks this assumption immediately. Partners arrive in a collective already working
in their own systems:

- Priya has her gardening club's Slack workspace
- Sam has her own team's Slack, a GitHub org, and a JIRA site
- Marcus has a separate JIRA project for event planning

None of these are shared. When Priya and Sam collaborate on a Project there is no
"collective Slack" — there is Priya's Slack or Sam's Slack, and whoever is dominant for that
context picks which is used.

The `discussion_bindings` and `task_bindings` tables have no `partner_id` anchor, so when the
platform posts to an external system it has no way to know whose token to use or which specific
container within that system to target.

Four further requirements surface in the same design:

1. **Container specificity.** A binding must capture not just "Slack" but "Slack channel
   #engagement-42 in Priya's workspace." For an Engagement this is a private channel. For a
   Project this might be a set of channels with different memberships.

2. **Provisioning.** When an Engagement starts the platform should be able to create a new
   private channel in the dominant partner's Slack workspace rather than linking to a
   pre-existing one.

3. **Multiple implementations per domain.** The Discuss and Track contracts (ADR-0066) are only
   proven portable when multiple real adapters implement each. This ADR lands enough adapters per
   domain to validate that the contracts are genuinely abstract: three external Discuss adapters
   (Slack, Email, GitHub Discussions) and two external Track adapters (GitHub Issues, JIRA).

4. **Store domain anticipation.** Document storage (GitHub Wiki, Confluence, OneDrive, iCloud
   Drive) requires the same per-partner credential model. The Store contract is deferred to
   ADR-0079 but `partner_integrations` is designed to accommodate it without a schema change.

## Decision

### 1. Replace collective-level credentials with partner-level credentials

New table `partner_integrations` — one row per partner per integration instance. A partner may
register multiple instances of the same `adapter_type` (two different Slack workspaces, two
JIRA sites):

```sql
CREATE TABLE partner_integrations (
  id                    UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id         UUID        NOT NULL REFERENCES collectives(id),
  partner_id            UUID        NOT NULL REFERENCES partners(id),
  -- workspace_id is present for the encryption scope only (credentials are encrypted with
  -- the workspace key per ADR-0062). It is NOT part of the uniqueness constraint — an
  -- integration belongs to the partner, not to any specific workspace they participate in.
  -- A partner in multiple workspaces registers their Slack once, not once per workspace.
  workspace_id          UUID        NOT NULL REFERENCES workspaces(id),
  adapter_type          TEXT        NOT NULL,
  -- Validated by the registry at registration time, not by DB constraint,
  -- so new adapter types (Store etc.) never require a migration.
  -- Phase 4 values: 'slack' | 'github-discussions' | 'email'   (Discuss)
  --                 'github-issues' | 'jira'                    (Track)
  -- Anticipated (ADR-0079): 'github-wiki' | 'confluence' | 'onedrive' | 'icloud-drive' | 'google-drive'
  display_name          TEXT        NOT NULL,   -- "Priya's firm Slack", "Sam's GitHub org"
  credentials_encrypted BYTEA       NOT NULL,   -- AES-256-GCM ciphertext, workspace key (ADR-0062)
  credentials_iv        BYTEA       NOT NULL,   -- 12-byte GCM nonce
  meta                  JSONB       NOT NULL DEFAULT '{}',
  -- Non-sensitive display config: workspace/org/site name, base URL, declared OAuth scopes.
  created_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (partner_id, adapter_type, display_name)
);
-- collective_id + partner_id membership is enforced at the service layer by the registry's
-- requireCollective + requireCaller guards (ADR-0014) — the same guards on every other
-- registry write. No additional DB constraint is needed.
```

`collective_integrations` is **not removed** — it remains for genuinely collective-level config
(shared notification channels, a collective-owned GitHub org for open-source work). It is no
longer the primary credential source for context-scoped bindings.

### 2. Anchor bindings to a partner integration + specific container

```sql
ALTER TABLE discussion_bindings
  ADD COLUMN partner_integration_id UUID    REFERENCES partner_integrations(id),
  ADD COLUMN container_id           TEXT,
  -- adapter-meaningful: Slack channel_id, GitHub {owner}/{repo}#{category},
  --                     JIRA is not used for Discuss (Track only)
  ADD COLUMN container_provisioned  BOOLEAN NOT NULL DEFAULT false;
  -- true = platform created this container; false = linked to pre-existing

ALTER TABLE task_bindings
  ADD COLUMN partner_integration_id UUID    REFERENCES partner_integrations(id),
  ADD COLUMN container_id           TEXT,
  -- adapter-meaningful: GitHub {owner}/{repo}, JIRA {site}/{projectKey}
  ADD COLUMN container_provisioned  BOOLEAN NOT NULL DEFAULT false;
```

`partner_integration_id` is nullable for backward compatibility — existing bindings without it
continue to resolve against `collective_integrations` as before.

Adapter dispatch resolves credentials in this order:
1. `partner_integration_id` — use that partner's encrypted credentials
2. Fall back to `collective_integrations` for the binding's `adapter_type`
3. No-op (log warning) if neither is configured

### 3. Dominant-partner rule per context type

The dominant partner is the partner whose integration credentials are offered at binding creation
time. Resolution is context-type-specific:

| Context | Dominant partner |
|---|---|
| Project | `projects.created_by_partner` |
| Engagement | The proposing partner (ADR-0044 — the one offering consultancy terms) |
| Forum | `forums.created_by` (collective for admin-created forums) |
| Review | `agents.owner_partner` of the agent under review |
| Question | The target partner (the one answering) |

At context creation the platform presents the dominant partner's registered integrations of the
relevant domain type. The dominant partner selects one (or skips). The binding is written once
and is **immutable after creation**. Binding migration (moving a context to a different container)
is explicitly deferred — a migration tool is a follow-on concern and must not block Phase 4.

### 4. Container provisioning

When creating a binding with `provision: true`, the adapter creates a new private container in
the external system (e.g. `conversations.create` with `is_private: true` in Slack, inviting the
relevant participant members). Provisioning is synchronous — the binding is not created if
provisioning fails. Declared OAuth scopes are stored in `meta` so the UI can warn before
attempting if required scopes are absent.

### 5. Discuss adapters in scope for Phase 4

| Adapter | Interface | Notes |
|---|---|---|
| Forum | Native spine (existing) | Already implemented; the basic DiscussionAdapter |
| Slack | DiscussionAdapter | Existing `adapters/slack/` — unified client, webhook ingress |
| Email | DiscussionAdapter | Existing `adapters/email/` |
| **GitHub Discussions** | DiscussionAdapter | **New** — threaded, categorised, full reply structure |

**GitHub Discussions** uses the GitHub GraphQL API (not REST). A Discussion maps to a spine
discussion; a DiscussionComment maps to a spine message. The container is a GitHub Discussions
category within a repository (`{owner}/{repo}` + `categoryId`). Provisioning creates a new
Discussion under the selected category.

GitHub Discussions is required to validate that the DiscussionAdapter contract is genuinely
portable across REST and GraphQL backends. Three external implementations (Slack, Email, GitHub
Discussions) prove the abstraction.

### 6. Track adapters in scope for Phase 4

| Adapter | Interface | Notes |
|---|---|---|
| Tickets | Native spine (existing) | Already implemented; the basic TaskAdapter |
| GitHub Issues | TaskAdapter | Existing `adapters/github-issues/` |
| **JIRA** | TaskAdapter | **New** — Atlassian REST API v3 |

**JIRA** maps a JIRA issue to a Tickets spine row; comments map to ticket comments. The container
is a JIRA project (`{site}/{projectKey}`). Key implementation notes:

- JIRA uses OAuth 2.0 (3-legged) rather than PAT. `credentials_encrypted` stores the refresh
  token; the adapter handles token refresh transparently before each API call. Access tokens
  must be cached in-memory with TTL derived from `expires_in` — one refresh-check per call,
  not one round-trip per call. This is an adapter implementation detail; the ADR does not
  mandate the cache strategy but implementers must not skip it.
- `meta` stores `{cloud_id, site_url, project_key, project_name}` for display.
- Webhook signature verification uses the `X-Hub-Signature` header (HMAC-SHA256).

JIRA is required alongside GitHub Issues to validate that the TaskAdapter contract works across
different task management paradigms. Two external Task adapters prove the abstraction.

### 7. Store domain — anticipated, deferred to ADR-0079

GitHub Wiki and Confluence are **Store domain**, not Discuss. A wiki page and a Confluence space
are versioned documents — Partners build and read them rather than exchanging threaded replies.
They require a StoreAdapter contract (interface: `UploadDocument`, `GetDocument`,
`ListDocuments`, `WatchChanges`) which is designed in ADR-0079 alongside OneDrive and iCloud
Drive.

Confluence has threaded page comments, but its primary identity is as a knowledge base. Treating
it as a DiscussionAdapter would shoehorn page-comment threads into a conversation model and lose
the document hierarchy, versioning, and space structure entirely. Store is the right domain.

Anticipated ADR-0079 adapter types: `github-wiki`, `confluence`, `onedrive`, `icloud-drive`,
`google-drive`. All will register via `partner_integrations` with no schema change.

## Implementation slices

This ADR ships in three independently-mergeable slices:

| Slice | Scope | Rationale |
|---|---|---|
| **1 — Credential model + existing adapters** | `partner_integrations` migration; ALTER `discussion_bindings` + `task_bindings`; update Slack, Email, and GitHub Issues adapters to resolve partner credentials first with `collective_integrations` fallback; new registry handlers for partner integration CRUD | Closes the architectural gap. All existing adapters become correct without shipping new integrations. |
| **2 — GitHub Discussions adapter** | New `DiscussionAdapter` using the GitHub GraphQL API | Proves the DiscussionAdapter contract is portable across REST and GraphQL backends. Three external Discuss implementations prove the abstraction. |
| **3 — JIRA adapter** | New `TaskAdapter` using Atlassian REST API v3 with OAuth 2.0 (3-legged) + token refresh | Proves the TaskAdapter contract across different paradigms and proves the credential model handles token-refresh flows end-to-end. |

Slices 2 and 3 depend on Slice 1 (the `partner_integrations` table and dispatch logic must exist before new adapters can register). Each slice is independently reviewable and mergeable to `develop`.

## Consequences

**Positive:**
- Partners bring their own external systems — no cross-partner credential sharing, no collective
  admin bottleneck for integration setup
- Multiple adapters per domain prove the contracts are genuinely abstract before Phase 5 scale
- JIRA + GitHub Discussions cover the systems Partners actually use in professional work
- JIRA's OAuth 2.0 path proves the credential model handles token-refresh flows, not just PATs
- Store adapters slot in with no schema changes when ADR-0079 lands

**Negative / trade-offs:**
- Per-partner credential management requires a UI registration flow — Partners must connect their
  own integrations rather than relying on a collective admin
- `collective_integrations` and `partner_integrations` coexist; adapter dispatch must explicitly
  check `partner_integration_id` first then fall back, and this logic must be documented clearly
- JIRA OAuth 2.0 (3-legged) is materially more complex to wire than PAT-based auth; the token
  refresh path adds an async concern to every JIRA API call
- Binding immutability means a misconfigured container requires a migration tool that does not
  exist yet
- Provisioned containers can be deleted or archived in the external system without the
  platform's knowledge (Slack channel archived, GitHub Discussion deleted). The binding
  continues to reference a dead container indefinitely. Detection requires either polling the
  external system or handling delete/archive webhook events; recovery requires the migration
  tooling that is explicitly deferred. Until that tooling exists, dead bindings surface as
  adapter errors at send time.

## What's deferred

Binding migration tooling. Multi-container bindings per context (e.g. a Project with one
channel per Associate). Store domain contract and adapters (ADR-0079). Confluence and GitHub Wiki
implementation. Real OAuth app registration for JIRA and GitHub in production (dev uses PATs).

## Alternatives considered

**Keep collective_integrations as the only model; add per-collective-per-adapter-per-partner
rows.** Would require expanding the `UNIQUE` constraint and retrofitting all binding lookups.
Rejected — the ownership model is conceptually wrong; the integration belongs to the partner's
workspace, not to the collective.

**Defer all of this to Phase 5.** Rejected — the existing Slack and GitHub Issues adapters
already have the wrong credential scope. Shipping JIRA and GitHub Discussions on top of the
broken model makes the cleanup worse, not better. Better to fix the foundation while adding the
new adapters.

## References

- ADR-0066 — spine-and-adapter pattern; §2.9 credential model this partially supersedes
- ADR-0062 — per-workspace AES-256-GCM encryption (same scheme for `credentials_encrypted`)
- ADR-0044 — consultancy engagement level (dominant partner definition for Engagements)
- ADR-0014 — multi-collective tenant isolation (all queries remain `collective_id`-scoped)
