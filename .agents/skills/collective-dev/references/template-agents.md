# Template agents (ADR-0095, promotion flow ADR-0109) — full procedure

A **template agent** is a collective-owned agent (`owner_scope='collective'`,
`is_template=true`) that gets **copied** into every new partner's workspace at
creation. The partner's copy is theirs from that point on — full CRUD, no
resync. Editing the template only changes what **future** partners receive;
existing copies are never touched, and there is currently **no** mechanism to
push a template update into copies people already have (a real gap, not yet
built — if you're asked to design that, it's new ground, not a quick patch).

## There is no "mark as template" toggle

You cannot flip `is_template` directly on an existing collective agent from
its detail page. The only write path is the **nomination → admin-approval**
flow:

1. **Create the agent normally**, partner-owned, through the standard
   agent-creation UI/API (name, classification, system prompt, response
   field, ACLs) — same as any other agent.
2. **Nominate it**: `POST /v1/agents/{id}/ownership-transfers` with `is_template: true`
   in the body (`services/registry/agent_nominations.go`, lines 20-27), or via
   the agent detail page's **Promote** tab, selecting kind = "Per-partner
   template" (`services/web/handlers_membership_web.go`, lines 180-186).
3. **A collective admin approves it** at `/nominations` ("Agent nominations"
   review queue, `services/web/templates/nominations.html`, lines 60-92) →
   `POST /agent-nominations/{id}/approve`
   (`services/registry/agent_nominations.go`, lines 174-209). This re-scopes
   the agent to `owner_scope='collective'` and sets `is_template` (the admin
   can override the nominator's template/singleton choice at approval time).
4. From that point, **every new partner's workspace gets a copy** at creation
   (`tools/provision-partner/store.go`'s `copyTemplateAgents`, called inside
   the provisioning transaction). **Existing** partners can be backfilled via
   `POST /v1/partners/{username}/seed-templates` — additive only: partners
   who already have a same-named agent keep theirs untouched.

The yellow **template** badge (Collective admin → Agents → Collective
agents, and the agent's own detail page) is `admin_agent_detail.html:11`
(`{{if index .Agent "is_template"}}<mark>template</mark>{{end}}`) — cosmetic,
set only as a side effect of step 3, never editable directly.

## What a template CANNOT carry

Anything that is structurally partner-owned cannot be pre-set on the
template row, because the template lives at `owner_scope='collective'` with
`owner_partner IS NULL`. Example: **`schedule_grant`** (the Schedule spine's
scheduling-front-desk designation, ADR-0162 §4) requires `owner_partner = $N`
(`services/gateway/internal/schedule/store.go`'s `SetAgentScheduleGrant`) — a partner
must explicitly grant it on **their own copy** after seeding; it is never
seeded pre-granted, by design (fail-closed, not a default).

## Not the same thing: the starter agents in `.agents/agents/`

`foundation-first`, `pick-me-some-music`, `say-it-better`, `start-here` and
`the-fixer` are **Claude Code** personas, read by
`tools/provision-partner/seed_fixtures.go` to seed the collective-owned starter
agents and skills. They are unrelated to in-product template agents and are never read
to create `agents` table rows with `is_template=true`. Don't confuse the two
when someone says "template agent."

## Historical note

The very first template agent (`tell-me-a-joke`) predates the
nominate/approve flow and was seed-authored directly in a migration
(`tools/migrate/migrations/20260607153000_seeded_template_agents.sql`,
an `UPDATE` flipping a pre-existing demo agent to
`owner_scope='collective', is_template=true` plus a backfill copy to every
existing partner). That migration-authored path still works mechanically but
is no longer how new template agents should be created — use the
nominate/approve flow (above) so the promotion is auditable and admin-gated.
