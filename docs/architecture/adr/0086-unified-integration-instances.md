# 0086 — Unified integration instances: one table, two owner scopes

- Status: Accepted
- Implementation: Implemented — one `integrations` table with `owner_scope` partner|collective (migration `20260606120000_unified_integrations`; `collective_integrations` replaced); `integration:manage` registry-checked (`20260606120100_integration_manage_permission`)
- Date: 2026-06-06
- Builds on: ADR-0062 (workspace keys), ADR-0066 (adapter framework), ADR-0070 (partner integration credentials)
- Supersedes: ADR-0070's two-table credential storage (its binding-ownership semantics stand); the collective_integrations table (2026-05-28)

## Context

Integrations existed at two levels with two different models:

- **Partner level** (`partner_integrations`, ADR-0070): multiple named instances per
  adapter type, credentials AES-256-GCM encrypted under the workspace key.
- **Collective level** (`collective_integrations`): ONE row per adapter type
  (`UNIQUE (collective_id, adapter_type)`), credentials in **plaintext JSONB**,
  bespoke admin UI, narrower adapter vocabulary.

Dogfooding (2026-06-06) surfaced all three consequences at once: the admin screen
was a one-off 1:1 form unlike the partner screen; future UX work would have to land
twice; and the lender rule (a binding must never depend on credentials its
resource-owner can't control) forced a special "collective fallback by adapter
type" dispatch branch that only works while collective level stays 1:1. The
plaintext storage was discovered during this work.

## Decision

One table, `integrations` (renamed from `partner_integrations`), holding every
credentialed integration instance. Each row has an **owner scope**:

- `owner_scope='partner'`: partner_id + workspace_id set (unchanged semantics).
- `owner_scope='collective'`: partner_id/workspace_id NULL — owned by the
  collective itself, managed by holders of the new `integration:manage`
  permission (granted to collective.admin).

Credentials are always encrypted (AES-256-GCM via libs/skills): the key id is the
workspace id for partner rows and the **collective id** for collective rows.
`workspace_keys` drops its FK to workspaces — it is the per-scope-UUID key table
(comment updated; a deleted workspace may orphan a useless key row, accepted).

**Bindings always name their instance.** `partner_integration_id` (wire name kept)
references an integrations row of either scope; the dispatch-time "fall back to
collective creds by adapter type" branch is deleted. The lender rule becomes one
uniform check:

> A caller may attach an integration to a binding iff the caller owns the
> instance AND owns the target forum (channel:manage at the forum's scope), OR
> the instance is collective-owned AND the caller holds channel:manage on the
> target (either scope).

**Inbound webhooks** try the secret of every registered instance of the adapter,
so multiple Slack workspaces can coexist. What a delivery may reach depends on the
instance that verified it (ADR-0093).

**One UI.** The admin Integrations tab renders the same component as Workspace
settings → Integrations (list + typed add form, multi-instance, display names),
pointed at collective-scope endpoints. Slack-type rows additionally surface the
inbound webhook URL and a Test action. Future UX improvements land once.

Existing plaintext `collective_integrations` rows are NOT ported — the table is
dropped and collective instances are re-registered through the new (encrypting)
UI. At decision time exactly one such row existed, in the dev environment.

## Consequences

- The gateway's `IsCollectiveAdmin` local-SQL check (an ADR-0015/0037 drift
  flagged by the 2026-06-06 authorization audit) is deleted with the handlers
  that used it; admin-ness for integration management is the registry-checked
  `integration:manage` permission.
- The collective adapter vocabulary widens to the full partner set (slack,
  github-discussions, github-issues, github-repo, jira, s3, email).
- Store backends (github-repo, s3) gain a collective-owned option for free —
  a collective can curate shared reference stores not tied to one member.
- Follow-up: Slack team_id-based instance matching as an optimisation over
  try-each-secret.
