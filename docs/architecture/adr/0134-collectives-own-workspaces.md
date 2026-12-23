# ADR-0134 — Collectives own workspaces; collective fixtures live in a collective workspace

**Status:** Accepted
**Implementation:** Implemented (PR #363)
**Date:** 2026-06-26
**Supersedes:** ADR-0094 in part — replaces its "a collective-owned agent has `workspace_id = NULL`" mechanism. The `owner_scope` concept and caller-pays metering from 0094 stand.
**Builds on:** ADR-0062 (skills/plugins + per-workspace encryption), ADR-0017 (workspaces), ADR-0094 (`owner_scope` on agents), ADR-0106 (`provision-collective` / `SeedCollectiveAgents`), ADR-0015 (RBAC)
**Relates:** ADR-0133 (Skills IDE — Medallion, the v0.6 flagship, epic #341). This is the foundation for the *collective-owned* side of that work: ADR-0133's Decision 4 "house catalog" and the collective fixtures (Concierge, authoring advisors, a collective Start Here) composing skills both need collective-*owned* skills, which are blocked until collectives can own a workspace. (The marketplace's curation of *partner-owned* skills rides existing rails and does not depend on this.)

---

## Context

Collective-owned agents (the Concierge, onboarding-guide, agent-builder — and the
authoring advisors we want to add) **cannot carry skills today**. Skills are
workspace-scoped: a skill body is encrypted with a per-workspace key
(`workspace_keys`), and the attach/decrypt paths find that key *by the agent's
`workspace_id`*. ADR-0094 made a collective agent's `workspace_id` **NULL**, so
there is no key to find — `handleAttachSkill` 404s, and ADR-0094 explicitly
*deferred* collective-scoped skills ("the boundary is hard"). The proof is the
seeded agent-builder: it has a (now-orphaned) plugin but **no skills** and runs on
`system_prompt` alone.

The cost is architectural irony: the platform's whole thesis is *reusable,
attributable, portable expertise via skills*, yet the cooperative's **own** agents
can't use a skill. Onboarding advisors that teach members how to build good skills
would, as collective fixtures, be unable to compose the very skills they preach.

Two options were weighed. (A) Make skills collective-scopable — add `owner_scope`
to skills, a `collective_keys` encryption tier, and branch the crypto/attach/
decrypt paths. This threads a new scope through the entire skill subsystem.
(B) Let a **collective own a workspace**, and put collective fixtures (agents +
their skills) in it — reusing the existing workspace/skill/key machinery
unchanged. We chose **B**: it concentrates the change in one concept instead of
scattering it across the skill+crypto code.

Verification made B cheaper than expected: **workspaces have no owner column at
all** — ownership is purely a `role_assignments` grant of `workspace.owner` at the
workspace scope (`00001_baseline.sql`: *"No owner_partner column — ownership is a
role_assignment"*). So "a collective owns a workspace" needs no surgery on
ownership; it needs a *marker* so the system can recognise the collective
workspace and gate edits to admins.

## Decision

A collective owns a single **collective workspace**; its fixtures (agents and the
skills they compose) live there and use the ordinary workspace machinery.

1. **Marker, not ownership change.** Add `workspaces.owner_scope` (`'partner' |
   'collective'`, default `'partner'`), mirroring `agents.owner_scope`. The
   collective workspace has `owner_scope='collective'`. Ownership itself stays
   RBAC; the marker exists so handlers + provisioning can identify it.
2. **Relax the agents constraint.** `agents_owner_scope_ownership` currently forces
   *collective ⇒ `workspace_id` NULL*. Change it so a collective agent **has** a
   `workspace_id` (the collective workspace) and still NULL `owner_partner`:
   ```sql
   (owner_scope='partner'    AND owner_partner IS NOT NULL AND workspace_id IS NOT NULL)
   OR
   (owner_scope='collective' AND owner_partner IS NULL     AND workspace_id IS NOT NULL)
   ```
3. **Edit = admins; use = everyone.** Operations *on a collective-owned workspace*
   (skill create/attach, agent edit) are gated by `agent:manage_collective` at
   collective scope — the capability collective admins already hold — branched on
   the workspace marker, with **no per-admin workspace grants** to maintain.
   Members **invoke** the agents through each agent's own ACL (`open`/`collective`),
   unchanged. (This is "only admins can switch into it.")
4. **Provisioning.** `provision-collective` creates the collective workspace
   (`owner_scope='collective'`) *before* `SeedCollectiveAgents`, seeds collective
   agents **into** it (`workspace_id` set), and copies the collective workspace's
   skills across, re-keyed via the normal workspace-key path. The
   `workspace_key` is created lazily by the existing `GetOrCreateWorkspaceKey`.
5. **Skills, keys, attach, decrypt: unchanged.** The instant a collective agent
   has a workspace, every existing skill path works — encryption under the
   collective workspace's key, attach via `agent_skills`, decrypt at invocation.
   That reuse is the entire point.

## Consequences

**Positive**
- Collective fixtures can compose skills through the exact partner machinery —
  the Concierge, onboarding-guide, the authoring advisors, a collective Start Here
  can all *think*, not just recite a system prompt.
- Minimal, well-shaped surgery: one marker column, one relaxed constraint, one
  `LEFT JOIN`, plus provisioning plumbing. No new crypto, no skill-scope rework.
- The platform's own thesis finally applies to the cooperative's own agents.

**Costs / risks**
- Supersedes ADR-0094's NULL-workspace mechanism; existing collective agents must
  be **backfilled** into the new collective workspace (in the same migration).
- A reserved per-collective workspace slug is introduced; it must not collide with
  a partner username (partner workspaces are slugged by username). Guard partner
  provisioning against the reserved slug.
- `provision-collective` gains skill-copy + re-key work it didn't do before
  (it copied agents only). Without it, collective skills won't propagate to new
  collectives.
- One latent inconsistency to clean while here: the agent-builder's orphaned
  plugin (workspace-scoped plugin behind a NULL-workspace agent) — it lands in the
  collective workspace cleanly under this model.

## Implementation plan

**Migration** `NNNN_collectives_own_workspaces.sql` (order matters — the backfill
violates the old constraint, so drop it first):
1. `ALTER TABLE workspaces ADD COLUMN owner_scope TEXT NOT NULL DEFAULT 'partner'
   CHECK (owner_scope IN ('partner','collective'));`
2. `ALTER TABLE agents DROP CONSTRAINT agents_owner_scope_ownership;`
3. Insert one collective workspace per existing collective:
   `INSERT INTO workspaces (collective_id, slug, display_name, owner_scope)
    SELECT id, 'collective', 'Collective Workspace', 'collective' FROM collectives
    ON CONFLICT (collective_id, slug) DO NOTHING;` (pick a slug guaranteed not to be
    a partner username — see guard below).
4. Backfill: `UPDATE agents a SET workspace_id = w.id FROM workspaces w
    WHERE a.owner_scope='collective' AND a.workspace_id IS NULL
      AND w.collective_id=a.collective_id AND w.owner_scope='collective';`
5. Re-add `agents_owner_scope_ownership` with the relaxed CHECK (above).

**Code**
- `services/registry/workspace_store.go` `ListWorkspaceAgents` — `JOIN partners ON
  owner_partner` → `LEFT JOIN`; emit empty username for NULL owner.
- Skill + agent edit handlers (`plugins_http.go` `handleAttachSkill`, skill
  create, `PUT /v1/skills/{id}`; `workspace_agents.go` agent edit) — load the
  target workspace's `owner_scope`; if `'collective'`, require
  `agent:manage_collective` at collective scope instead of `skill:write`/`agent:edit`
  at the workspace. (Partner path unchanged.)
- `tools/provision-partner/store.go` — add `ProvisionCollectiveWorkspace(cid)`
  (create the collective workspace `owner_scope='collective'`); call it in
  `runProvisionCollective` before `SeedCollectiveAgents`; extend `SeedCollectiveAgents`
  to insert collective agents with `workspace_id`; add a collective-skill copy +
  re-key step (decrypt c0's collective-ws skill, re-encrypt under the new
  collective ws key, recreate `agent_skills` links).
- Reserved-slug guard: reject the collective slug as a partner username in
  partner provisioning / activation (`provision-partner/store.go`,
  `AcceptInvitation`).

**Tests**
- Unit: relaxed constraint accepts collective agent + workspace; `ListWorkspaceAgents`
  returns collective agents (NULL owner) without dropping them.
- e2e: admin creates a skill in the collective workspace and attaches it to a
  collective agent; a member invokes that agent and the skill body is composed in;
  a non-admin cannot edit the collective workspace; `provision-collective` for a new
  collective creates the collective workspace and seeds fixtures + skills into it
  with a fresh key; backfill moves the existing Concierge/onboarding/agent-builder
  into the collective workspace.

**Out of scope (follow-ups):** per-partner personalization of collective agents
(still deferred, as in 0094); YNH-bundle export of a collective workspace (verify
it assembles like any workspace — likely fine, flag if not).

## Alternatives considered

- **Collective-scoped skills (`collective_keys` + `owner_scope` on skills).**
  Honest but invasive — a new encryption tier and scope threaded through the skill
  subsystem. Rejected for B's reuse.
- **A synthetic system partner owns the collective workspace.** Works, but a fake
  partner is a smell; the explicit `owner_scope` marker is cleaner and symmetric
  with agents.
- **Prompt-only collective fixtures (status quo).** Abandons the skills thesis for
  collective agents. Rejected.
