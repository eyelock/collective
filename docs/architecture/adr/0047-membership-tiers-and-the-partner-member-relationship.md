# ADR-0047: Membership tiers & the Partner↔member relationship

**Status:** Accepted
**Implementation:** Implemented — this PR (Capability #8). Schema (`network_membership`,
`project_engagements`, `engagement_shares`, `nominations` + `scope_type='engagement'` +
`engagement.associate` role + 7 permission slugs); registry domains + transitions + web + CLI;
validated by unit + fake-store tests and the `tests/e2e/32-contractor-network.sh` twin.
**Date:** 2026-05-26
**Supersedes:** —
**Superseded by:** ADR-0077 **in part** — the project-engagement mechanics (§4, §5, and the graduate/conclude rows of §6) retire; the single-actor model, the `network_membership` edge, and the nomination path stand.

## Context

Capability #8 (FR5–8, FR58, FR63, FR64, FR72, FR77, FR78) introduces the
**Contractor → Associate → Partner** membership ladder. Until now the only
actors are `partners` rows (seed-only, one minimal table — `id`, `collective_id`,
`username`, `display_name`) and the only roles are `workspace.owner` /
`workspace.co_admin` / `collective.admin`, assigned via `role_assignments` at
`scope_type ∈ {workspace, collective}` (ADR-0015). There is no notion of a
contractor, an associate, an introducing Partner, a project engagement, or a
membership lifecycle.

Project-scoped access and messaging did not yet exist when this capability was
designed, so it lays the minimal foundation they grow into.

Two modelling questions had to be settled before any code:

1. **Are contractors/associates a separate entity, or the single `partners`
   actor?** The codebase already prefers *relationships as rows, not status
   columns* (workspaces have "no `owner_partner` column — ownership is a
   `role_assignment`"). Identity is collective-local and seed-only.
2. **Is "tier" a property of the person, or of the introducing relationship?**
   FR6/FR7/FR64 are relationship-shaped ("*their* curated network", "limited to
   what *their introducing Partner* shared", "graduate a contractor *in their
   network*"); FR63 is collective-shaped ("nominate for *Partner membership*").

## Decision

1. **Single actor table.** Contractors, Associates, and Partners are all rows in
   `partners`. There is no separate contractor/associate entity and no `kind`
   column. Identity for invited members is collective-issued (ADR-0048).

2. **Hybrid tier.**
   - **Contractor** and **Associate** are *edge-scoped*: a `network_membership`
     row (`introducer_partner_id → member_partner_id`, `tier`, `annotation`,
     `status`) per introducing Partner. A person can be a Contractor to one
     Partner and unknown to another; graduation by one Partner is local to that
     edge.
   - **Partner** is *collective-level standing* — a workspace + `workspace.owner`
     (ADR-0017). It is not represented on the edge; an Associate becomes a
     Partner only by nomination + approval, at which point the introducing edge
     is dissolved.

3. **The Partner↔member edge is first-class and observable.** It carries the
   Partner's private `annotation` (FR6), is the scope for `network:manage`, the
   anchor for messaging (FR78, ADR-0047 §messaging → `messages.edge_id`), and the
   identity used for metering/logging attribution (ADR-0049). Relationship
   actions emit outbox events carrying both partner ids.

4. **Project engagement is a first-class entity** (`project_engagements`, owned by
   a workspace, `status: active|concluded`) and a **new `role_assignments`
   scope** `scope_type='engagement'`. An Associate holds the new
   `engagement.associate` role at `scope_type='engagement', scope_id=<engagement>`
   — the membership marker **and** the revoke handle. This is the seam Capability
   #3 (multi-Partner collaboration workspaces) later extends.

   `project_engagements` carries a **nullable `project_id FK`** → `projects(id)`.
   When set, the engagement's tracked work lives in `project_tasks` /
   `project_deliverables`; the contractor's agent can be added to
   `project_agents` (FR48/FR49 `assignee_agent` pattern). NULL until the
   engagement graduates into a project. This FK costs nothing now and avoids a
   migration when Capability #3 wires the two domains together.

5. **Capability reach reuses the existing per-Partner ACL** (`agent_acls`,
   `subject='partner:<uuid>'`; ADR-0015/0018) — "selectively share" (FR6) /
   "limited to what shared" (FR7) need no new sharing mechanism. Each share an
   engagement makes is mirrored in `engagement_shares` so concluding the
   engagement (FR77) **cascade-revokes exactly those ACL rows + the
   engagement-scoped role assignment in one transaction**, with the usual
   `acl_changes` audit snapshot (ADR-0019).

6. **State machine + transition authority** (permission slugs, ADR-0015; written
   by dedicated slug-gated handlers, **not** the generic `/v1/roles/{assign,
   revoke}` endpoint — which rejects `scope_type='engagement'` by design,
   ADR-0043):

   | Transition | FR | Authority (slug @ scope) |
   |---|---|---|
   | add / annotate / remove network entry | FR6 | `network:manage` @ workspace (owner, co_admin) |
   | invite a brand-new member | FR72 | `network:invite` @ workspace (**owner only** — mints an identity) |
   | graduate Contractor → Associate (into an engagement) | FR5/FR64 | `engagement:create` @ workspace (owner, co_admin) |
   | revoke / conclude engagement | FR77 | `engagement:revoke` @ workspace (owner, co_admin) |
   | nominate Associate → Partner | FR63 | `membership:nominate` @ workspace (**owner only**) |
   | approve a nomination | FR63 | `membership:approve` @ collective (**collective.admin only**) |

   The clean line: `network:manage` wires edges to *existing* identities;
   `network:invite` mints a *new* one — so invite is owner-gravity, alongside
   nominate. **Approve** is held out of every workspace role: full membership is
   a collective decision (mirrors ADR-0043's reasoning for `collective_admin:grant`).

## Consequences

- **No new actor type to thread through auth, tenant isolation, or billing** —
  associates/contractors are partners, so existing per-Partner metering, ACL
  resolution, and `collective_id` scoping (ADR-0014) apply unchanged.
- **`scope_type='engagement'` is a third scope.** The generic role endpoints stay
  `{workspace, collective}`-only (ADR-0043); engagement assignments are written
  by the engagement/graduate handlers, exactly as workspace creation writes
  `workspace.owner` directly.
- **Revocation is exact and audited** — `engagement_shares` makes "what did this
  engagement grant" a first-class question, so FR77 never leaves a dangling ACL.
- **Approving a nomination does real work** (provision workspace + `workspace.owner`
  + dissolve edge) — built atomically; see ADR-0048 for the identity half.
- **Seed change ⇒ DB reset** locally (new slugs/role/scope); CI boots fresh.

## Alternatives considered

- **Person-level tier (a `membership_status` column on `partners`).** Rejected —
  it can't express "Contractor to P, unknown to Q", contradicts the
  relationships-as-rows convention, and gives FR6/FR7/FR77 nowhere to hang
  per-edge annotation / shared-scope / revoke.
- **Contractor as a profile-only record (no `partners` row until graduation).**
  Rejected (see ADR-0048 context) — FR78 messaging + the requested
  metering/logging/configuration between Partner and contractor all need a real,
  observable identity; the single-actor model keeps one metering/audit path.
- **Engagement as a label string on the edge + ACL rows (no entity, no scope).**
  Rejected — no lifecycle object for FR58/FR77, weaker audit, and nothing
  structured for Capability #3 to extend.

## References

- ADR-0014 (tenant isolation), ADR-0015 (permission-slug RBAC), ADR-0017
  (one workspace per Partner), ADR-0018 (ACLs vs access), ADR-0019 (ACL audit
  snapshots), ADR-0043 (role assignment is permission-gated)
- ADR-0048 (invitations & collective-issued identity), ADR-0049 (associate cost
  attribution) — the other two halves of Capability #8
- PRD FR5, FR6, FR7, FR8, FR58, FR63, FR64, FR72, FR77, FR78
