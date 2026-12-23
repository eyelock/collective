# ADR-0045: Collaboration projects — a collective-scoped, N-party domain

**Status:** Accepted
**Implementation:** Implemented — registry `projects` domain (`projects`, `project_agents`, `project_tasks`, `project_deliverables`) + `/v1/projects…` endpoints; gateway `GET /v1/projects/suggestions` (FR23); web `/projects` pages; `collective project …` CLI. `project_tasks`/`project_deliverables` have since dissolved into the unified tickets spine (ADR-0072, migration `20260601212844_unify_tasks_tickets`).
**Date:** 2026-05-26
**Supersedes:** —
**Superseded by:** ADR-0072 **in part** — the `project_tasks`/`project_deliverables` sub-domain; the projects container and N-party domain stand.

## Context

Phase 3 #3 (FR23/FR48/FR49/FR50) introduces **collaboration projects**: spaces where several Partners *and* their agents work together, tracking tasks and deliverables. The PRD's renovation narrative is the target — *"Sam's project management agent, Marcus's property agent, Alex's costing input, and Jo's compliance agent all present directly… without [Sam] lifting a finger."*

This is the heaviest new shared backend in the web workstream, and it lands on a substrate with two hard properties:

- **Every existing engagement primitive is bilateral.** `questions`, `review_threads`, and consultancy all encode exactly one asker and one target (`asker_partner`/`target_partner`, a single `agent_id`).
- **A Partner is always the actor.** The call-token asserts *"agent A acting on behalf of partner P"* (`CallTokenClaims`, ADR-0032); `interactions.caller_partner` is `NOT NULL`; RBAC subjects are Partners (`role_assignments.partner_id`); **agents are not principals** — agent access is the separate `agent_acls` mechanism.

## Decision

**1. A new first-class `projects` domain, not a generalised review.** A project is N-party and symmetric (no asker/target); its centre of gravity is *structured artifacts* (tasks, deliverables), not a conversation. Generalising the bilateral `review_threads` to fit would distort it. New tables: `projects`, `project_agents`, `project_tasks`, `project_deliverables`.

**2. Collective-scoped — a peer of `workspaces`, not nested under one.** A project's members are drawn from many workspaces, so it hangs off `collective_id` (ADR-0014) directly. Forcing an "owning workspace" would re-introduce the fake-ownership distortion we rejected.

**3. Agents are members that act *on behalf of their owner* (FR49) — not autonomous principals.** "Present directly, no relay" means any member (or the Concierge, or a project event) can engage an agent in-project without its owner conducting. But every agent write stays attributed `(agent_id, owner_partner)` and accountable to that owner — the existing call-token model, with P = owner. We explicitly **rejected** an ownerless agent principal: it would break metering, RBAC, and ADR-0031's trust model, and create an accountability hole.

**4. Membership is split to match the substrate.**
- **Partner membership is RBAC.** A Partner is in a project iff they hold a project-scoped `role_assignment` — `scope_type='project'`. This adds `'project'` as a third value to the `scope_type` CHECK (was `('workspace','collective')`), extending ADR-0015 cleanly. There is no `project_members` table, exactly as there is no `workspace_members` table. Two seeded system roles: `project.owner`, `project.member`.
- **Agent membership is a thin `project_agents` table** (agents can't be RBAC subjects), mirroring how `agent_acls` lives beside RBAC. `owner_partner` is denormalised on the row so writes attribute without a join.
- "Who's in the project" is composed at read time from the two — no polymorphic member table (which would have no clean FK and would fork Partner authority).

**5. Structured work uses real-FK pairs, not string discriminators.** `project_tasks` carries `assignee_partner | assignee_agent` (CHECK: at most one) so a task is assignable to a Partner *or* an agent (the FR49 payoff), and `created_by_partner NOT NULL` + `created_by_agent NULL` so authorship records the accountable Partner even when an agent authored it — the same shape `interactions` uses. Status is a tight enum (`todo/in_progress/blocked/done`). Deliverables are **first-class** (`project_deliverables`) — the artifact a project exists to produce, distinct from a unit of work — kept lean (no acceptance lifecycle yet), optionally linked to a producing task.

**6. FR23 is a read-side derivation over `interactions`, not a new signal.** The Concierge suggests a project when a Partner has engaged agents owned by ≥2 *other* Partners. That evidence already lives in `interactions` (`caller_partner` × `owner_partner`). We **rejected** reusing/extending `demand_signals`: ADR-0034 scoped it to *unmatched* demand ("a gap has no agent") — FR23 is the opposite, work that *did* match. The gateway computes clusters on demand (`GET /v1/projects/suggestions`); accepting a suggestion is a client-side project-create. No new store; dismissal-state deferred.

**7. Project creation is the deliberate RBAC bootstrap exception.** A project-scoped role cannot gate creating a project that does not yet exist, and there is no collective-baseline-role precedent. So creation is gated **only by authenticated collective membership** (not a permission slug), and the creator is granted `project.owner` atomically in the same transaction (mirroring `CreateWorkspaceWithOwner`). This is the single action not behind a `project:*` slug; every other project action is permission-checked at `('project', projectID)`. Permission slugs: `project:read`, `project:contribute` (the new "do work" verb), `project:edit_meta`, `project:archive`, `project_admin:grant`.

## Consequences

- **`role_assignments.scope_type` now admits `'project'`.** A schema change requires a fresh DB locally (`CREATE TABLE IF NOT EXISTS` won't alter the existing CHECK) — consistent with the rest of `postgres-init.sql`.
- **Authority stays single-sourced.** Partner authority is RBAC everywhere; agents stay beside it. No second place defines what a Partner may do in a project.
- **The bootstrap exception is a real (narrow) deviation from ADR-0015's "code checks permission slugs" invariant**, scoped to creation only and documented here so it isn't mistaken for an oversight. If a collective-baseline-role concept lands later, creation can move behind a `project:create` slug without touching callers.
- **Agent autonomy is staged, not foreclosed.** Agents can be assigned and attributed today; event-triggered autonomous action is a later increment the foundations already support.
- **Deliverables can grow a lifecycle later** (submit→accept) without migration pain — adding a nullable `status` is additive.
