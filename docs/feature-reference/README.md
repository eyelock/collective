# Feature Reference

Developer walkthroughs for every capability Collective ships. Each one:

- documents a workflow the platform supports, using the CLI and raw HTTP
- has an executable twin under [`tests/e2e/`](https://github.com/eyelock/collective/tree/main/tests/e2e/) that asserts every "Expected" block
- carries numbered test IDs (T1.1, T1.2, …) so a CI failure points at a single line in the script and the matching section here

**Not a developer?** The [Tutorials](/tutorial/README.md) are the right starting point — they use the web UI and don't require CLI knowledge. Come back here when you want the full technical depth on a specific capability.

---

## Platform foundations

| Tutorial | E2E script | Covers |
|----------|-----------|--------|
| [First Interaction](./first-interaction.md) | [`01-first-interaction.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/01-first-interaction.sh) | Login → discover → broker → see the event flow through |
| [Access Control](./access-control.md) | [`02-access-control.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/02-access-control.sh) | JWT gates, open access, owner override, partner-deny |
| [Observability](./observability.md) | [`03-observability.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/03-observability.sh) | Outbox → logger → interactions → meter chain |
| [Architecture Walkthrough](./architecture-walkthrough.md) | (docs only) | A single request traced through every service |
| [MCP Stdio Server](./termq-adapter.md) | (manual) | MCP server exposing the platform to Claude Code, Cursor, TermQ |
| [Async Task Mode](./async-tasks.md) | (docs only — MCP-client feature) | ADR-0064: `interact` + `ask` as MCP task tools — fire, get a task handle, poll `tasks/get`/`tasks/result`; covers long-running agents and approval-gated (`pending_approval`) interactions |
| [Capability Probes](./capability-probes.md) | [`06-capability-probes.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/06-capability-probes.sh) | `engagement_level=probe` through the gateway + Concierge fan-out |
| [Safety Wrapping](./safety-wrapping.md) | [`09-safety-wrapping.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/09-safety-wrapping.sh) | Gateway wraps every assistant response with FR35/36/37 safeguards |
| [LLM-Driven Agents](./llm-agents.md) | [`10-llm-agents.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/10-llm-agents.sh) | Gateway calls Anthropic when `ANTHROPIC_API_KEY` is set; canned fallback |

## Workspaces & access control

| Tutorial | E2E script | Covers |
|----------|-----------|--------|
| [Workspace Management](./workspace-management.md) | [`11-workspace-management.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/11-workspace-management.sh) | Workspaces, create agents, grant/revoke ACLs live, co-admins |
| [Permission Changes Are Live](./permission-changes-live.md) | [`12-permission-changes-live.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/12-permission-changes-live.sh) | Preview/effective/history/access-test surfaces; ACL edits without restart |
| [Partner-Hosted Runtimes](./partner-runtime.md) | [`27-partner-runtime.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/27-partner-runtime.sh) | Agents on Partner infrastructure; call-token JWKS verification |

## Engagement types

| Tutorial | E2E script | Covers |
|----------|-----------|--------|
| [Questions](./questions.md) | [`07-questions.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/07-questions.sh) | `engagement_level=question` — human-to-human asks via the inbox |
| [Notifications](./notifications.md) | [`08-notifications.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/08-notifications.sh) | Notifier service + notifications/mark-seen (FR30 question lifecycle) |
| [Review Engagement Level](./review-level.md) | [`13-review-level.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/13-review-level.sh) | Multi-turn `review` threads, per-turn notifications, resolve + expire lifecycle |
| [Consultancy Engagement Level](./consultancy-level.md) | [`30-consultancy-level.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/30-consultancy-level.sh) | Formal compensated engagement: propose → accept/decline → multi-turn → resolve |
| [Consultancy SLA Enforcement](./consultancy-sla.md) | [`34-consultancy-sla.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/34-consultancy-sla.sh) | Per-turn response clock; breach detection + notification |
| [Intervening in an Interaction](./intervene.md) | [`39-fr31-intervene.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/39-fr31-intervene.sh) | Approval gate: park → owner approve/stop before agent runs |
| [The Identity Moment](./identity-moment.md) | [`45-identity-moment.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/45-identity-moment.sh) | ADR-0074 slice 1: an agent-handled `assistant` ask surfaces to **both** owner and asker (`/v1/me/interactions`); guarded single read (404 to non-parties); folded into the home stream as the `ask` kind; **C2** — the agent's owner is notified (`ask_answered`, deduped, linking to `/collab/ask/{id}`) when their agent answers; **ADR-0078** — a multi-turn conversation stamped with a shared `conversation_id` (inside the payload) collapses to ONE stream row, stitches chronologically at `/collab/conversation/{id}` (party-guarded), and yields one living owner notification (`ask_conversation_answered`) bumped by later turns |
| [Deepen and Graduate](./deepen-and-graduate.md) | [`46-deepen-and-graduate.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/46-deepen-and-graduate.sh) | ADR-0074 slices 2–3: agent→human handoff from either side (asker continues with the owner; owner steps in with the asker — both source-linked reviews) + graduate-to-consultancy (free→paid on accept); the **transition log** (`/v1/collab/{kind}/{id}/transitions`, party-guarded); superseded rungs leave the stream, deepest rung wins |
| [The Store Spine](./store-spine.md) | [`47-store-spine.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/47-store-spine.sh) | ADR-0079: workspace-owned, plural, **adapter-backed** stores (native — encrypted at rest; github-repo — read/reference; s3 — partner-brings-bucket, read-write) holding file + link **items**; **bindings** both grains (a store → a collaboration/project; one item → a conversation), party-guarded reads with silent denial; the third **🗃 store** medium chip on the home + person streams; the `collective store` CLI verbs; web library page + the per-context **Store section** (bind/reference by name, never a UUID; the public interaction id keys collaboration bindings). **ADR-0085 packaging crates** — bind a crate to a **skill** (owner-private curation) so its items ship in every YNH bundle carrying the skill, flat under `skills/<name>/references/` (collisions fail loud); the store→**agent** binding survives as the **runtime grain** |
| [Archived-Forum Retention](./forum-retention.md) | [`48-forum-retention.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/48-forum-retention.sh) | ADR-0090: the logger hard-deletes forums archived past `FORUM_RETENTION_DAYS` (default 180; `<=0` disables) with their discussions/messages/members/bindings/feed rows in one transaction; a discussion-sourced task dissolves to standalone instead of locking; transition-log + usage records deliberately kept; fresh archives untouched |
| [Context Directory](./context-directory.md) | [`49-context-directory.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/49-context-directory.sh) | ADR-0096: the "Open a context →" footer promoted to a first-class `/directory` — ONE filterable list (filters, not tabs) of every openable context, built from the live registry (members + live agents), never history, so a non-resolvable name can't be offered (the 404 class dies by construction); tier (Partner/Associate, ADR-0077) rides on `/v1/members` as the badge axis; collective-scoped agents (ADR-0094) appear under no partner; contractor cards stay on Network; rows open provenance-tagged contexts — people at `/people/<handle>`, agents at owner-qualified `/agents/<owner>/<name>` (ADR-0098) |

## Building & publishing agents

| Tutorial | E2E script | Covers |
|----------|-----------|--------|
| [The Web UI](./web-ui.md) | (manual) | Login flow (OIDC + PKCE), agent detail, ACL editor, inbox, reviews |
| [The Agent Builder](./agent-builder.md) | [`15-agent-builder.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/15-agent-builder.sh) | Guided 5-step wizard: no JSON, no CLI, resumable across browser restart |
| [Downloadable Plugins (YNH Export)](./ynh-export.md) | [`16-ynh-export.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/16-ynh-export.sh) | `collective publish` → marketplace-visible; YNH-compatible bundle; the prompt goes only to members who can edit the agent |
| [Guided Onboarding](./onboarding.md) | [`19-onboarding.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/19-onboarding.sh) | `onboarding-guide` agent walks new Partners: workspace → agent → publish |
| [Skills + YNH Integration](./ynh-skills.md) | [`41-ynh-skills.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/41-ynh-skills.sh) | Plugin/skill model, PATs, encrypted-at-rest bodies, Ed25519-signed bundles; **packaging crates travel in the bundle** (ADR-0085 — a crate bound to a skill materialises flat under `skills/<name>/references/`; the agent bundle no longer carries `agents/<slug>/references/`) |
| [Runtime Skill Injection (Sovereign)](./runtime-skill-injection.md) | [`60-runtime-skill-injection.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/60-runtime-skill-injection.sh) | A platform agent **uses** its enabled skills at runtime (ADR-0138 Sovereign path): full body composed into the run, separate from the persona, live-resolved with a fail-closed RBAC collective cap |
| [The Orchestrated Concierge](./concierge-orchestration.md) | [`40-concierge-tool-use.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/40-concierge-tool-use.sh) | Claude tool-use loop: discover → probe → broker via five tools |
| [Collective-Owned Agents](./collective-owned-agents.md) | [`50-collective-owned-agents.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/50-collective-owned-agents.sh) | ADR-0094: a new `owner_scope` (`partner`\|`collective`) lets the platform fixtures (concierge, agent-builder, onboarding-guide) belong to the tenant — NULL `owner_partner`/`workspace_id` (CHECK ties scope→nullability; partial unique on name; `collective_id` stays NOT NULL); they leave every partner's `/me` lists and are managed in admin → Agents under a **Collective agents** sub-tab beside **User agents**; management = registry-checked `agent:manage_collective` on `collective.admin` (web shows admin-only hints, the `/v1/agents` + `loadAgent` JOINs go LEFT or collective agents vanish); cost follows the **caller** (the calling partner is stamped on usage/interaction rows); collective agents are **approval-exempt** |
| [Seeded Template Agents](./template-agents.md) | [`51-template-agents.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/51-template-agents.sh) | ADR-0095: tell-me-a-joke/tell-me-a-secret become collective-owned **templates** (`is_template`, fixed UUIDs preserved) — the moulds every new partner's workspace is cast from; `ProvisionPartner` copies the CURRENT template set (fresh UUID + carried ACLs) in the same transaction; one-time backfill gave the existing cast their copies; **copy-on-create ONLY** — template edits never sync to existing copies; admin "seed templates to partner" escape hatch (`agent:manage_collective`, idempotent); partner copies get **HIDE** (`hidden_at`, reversible, hide ≠ delete — drops from `/me`/Discover/Directory/marketplace but stays editable); templates editable at `/admin/agents/{id}` (the ADR-0094 §4 management surface, ADR-0091 display-hint contract) |

## Channels & communications

| Tutorial | E2E script | Covers |
|----------|-----------|--------|
| [Channel Adapters](./channels.md) | [`18-channels.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/18-channels.sh) | Email (SMTP/GreenMail) + Slack adapters; delivery tick |
| [Inbound Channels](./inbound-channels.md) | [`20-inbound-channels.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/20-inbound-channels.sh) | IMAP poll → claim → dispatch; inbound email that carries the `X-Collective-Subject-ID` header reaches its review or question (ADR-0102) |
| [Email Integration](./email-integration.md) | [`53-email-integration.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/53-email-integration.sh) | ADR-0102: email as collective-managed instance — create, test credentials (SMTP probe), designate as notification sender |
| [Discussion Forums](./discussion-forums.md) | [`33-discussion-forums.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/33-discussion-forums.sh) | N-party forums with AI agents as first-class participants; `@mention` → metered reply; self-serve creation, forum ownership as RBAC, the integration lender rule, archive |
| [External Integrations](./integrations.md) | _instance CRUD + inbound: ch33 §K/§L; s3: ch47 (full mirror twin needs mock-adapter infra)_ | ONE `/v1/integrations` resource, authz per loaded row (ADR-0097): partner + collective owner scopes, edit-in-place (PATCH credential merge — blank keeps, non-empty overwrites), per-instance container browse. Slack, GitHub Issues, GitHub Discussions (GraphQL, repo#category), JIRA (OAuth 2.0 token refresh), github-repo + s3 stores. Binding with `partner_integration_id`. Inbound webhooks verify against any registered instance; reach depends on whose it is (ADR-0093). `api_base` override for local mock testing. |

## The collective & network

| Tutorial | E2E script | Covers |
|----------|-----------|--------|
| [Collaboration Workspaces](./collaboration-workspaces.md) | [`31-collaboration-workspaces.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/31-collaboration-workspaces.sh) | N-party projects with Partner + agent members; projects group the unified Tasks |
| [Tasks, First-Class](./tasks.md) | [`44-tasks-first-class.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/44-tasks-first-class.sh) | Unified Task (ADR-0072): quick-capture draft → promote → bind; project-optional; partner/agent assignee; `todo/in_progress/blocked/done` |
| [Contractor Network](./contractor-network.md) | [`32-contractor-network.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/32-contractor-network.sh) | ADR-0077: contractor cards (a contact, not a user) → bring on board → durable `associate` edge; project shares that lapse on archive; explicit removal cascade; nominate → Partner |
| [Associate Visibility](./associate-visibility.md) | [`52-associate-visibility.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/52-associate-visibility.sh) | ADR-0099: one symmetric rule — A sees Associate B iff A introduced B, they share an ACTIVE project, or they're same-introducer bubble-mates; Partner-only surfaces; mention quick-intro; archive lapses visibility |
| [Profile Visibility + Public Showcase](./public-profile.md) | [`42-public-profile.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/42-public-profile.sh) | FR69 profile visibility (public/collective/private); FR71 unauthenticated `/public` capability showcase |
| [Invite Activation](./invite-activation.md) | [`43-invite-activation.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/43-invite-activation.sh) | FR72 reshape (ADR-0069): lighter invites + invitee self-named activation on `/public?invite=` |
| [The Schedule Spine](./schedule-spine.md) | [`68-schedule-spine.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/68-schedule-spine.sh) | ADR-0162 (FR8, S1-S5): weekly availability windows + dated exceptions, IANA-tz anchored; discrete-slot booking hold → confirmed/declined/cancelled lifecycle; purpose required (markdown), optional `source_kind`/`source_id` collaboration link; anchor-decides authz (booker/bookee/source-party, else `schedule:read`/`manage` override); web availability editor and Agent policy tab on the Schedule page, the booking flow off a person's context, the booking detail page, and the inbox hold item; outbound ICS export + subscribable calendar feed (S3); inbound iCal/CalDAV adapters with auto-confirm (S4); agent-mediated confirm with fail-closed revert to human (S5); the FR8 migration seam — contractor cards render the structured weekly windows and the freetext availability enum is gone from schema, code, and UI |

## Intelligence & demand

| Tutorial | E2E script | Covers |
|----------|-----------|--------|
| [Demand Signals](./demand-signals.md) | [`21-demand-signals.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/21-demand-signals.sh) | Concierge records unmatched demand into `demand_signals` |
| [Capability Gap Reports](./gap-reports.md) | [`23-gap-reports.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/23-gap-reports.sh) | Collective-wide gap report: normalized grouping, strong/weak split, weighted score |
| [Agent Suggestions](./agent-suggestions.md) | [`24-agent-suggestions.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/24-agent-suggestions.sh) | Per-Partner opt-in prompts from your own recurring unmatched demand |
| [Agent Recommendations](./agent-recommendations.md) | [`26-agent-recommendations.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/26-agent-recommendations.sh) | Suggest existing unused agents that match a recurring demand pattern |
| [Demand Signal Retention](./demand-retention.md) | [`25-demand-retention.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/25-demand-retention.sh) | Logger hard-deletes signals past retention window (default 90d) |

## Billing & operations

| Tutorial | E2E script | Covers |
|----------|-----------|--------|
| [Billing Reports](./billing-reports.md) | [`17-billing-reports.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/17-billing-reports.sh) | Usage aggregates, cost distribution, CSV export, `billing:read`/`billing:configure` |
| [Recognition & Dashboards](./recognition-dashboards.md) | [`28-recognition-dashboards.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/28-recognition-dashboards.sh) | Per-agent analytics, escalation rate, recognition badges |
| [Collective Admin Console](./admin-console.md) | [`29-admin-console.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/29-admin-console.sh) | `/admin` home: members, agent oversight, billing link; `collective.admin` gated |
| [Service-Health Status](./service-health-status.md) | [`69-service-health-status.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/69-service-health-status.sh) | `GET /v1/status`: anonymous OK/Bad, `collective:admin` full detail (reachable/latency/error); `/about`'s live status panel |

## Compliance

| Tutorial | E2E script | Covers |
|----------|-----------|--------|
| [Interaction History Deletion](./interaction-deletion.md) | [`36-interaction-deletion.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/36-interaction-deletion.sh) | GDPR erasure: hard-delete interactions + outbox + aggregates, receipt issued |
| [Data-Processing Consent](./consent-management.md) | [`37-consent-management.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/37-consent-management.sh) | Partner views platform data holdings; opt-out of analytics/training processing |
| [Agent Withdrawal](./agent-withdrawal.md) | [`38-agent-withdrawal.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/38-agent-withdrawal.sh) | EU AI Act: terminal withdrawal, unpublishes from marketplace, notifies callers |

---

## Personas

The seed is a fictional collective: a small group of
Partners and their web of associates and contractors. Login Partners use password `dev`.

### Login Partners (Keycloak users, password `dev`)

| Persona | Username | Role in the story | Their agents | Story moment |
|---------|----------|-------------------|--------------|------------------|
| **Kai** | `kai` | Tech builder. Founding collective.admin. Owns his copies of the joke/secret demo agents (ADR-0095 — the canonical rows are collective-owned templates now); manages the **collective-owned** concierge / agent-builder / onboarding-guide fixtures + templates as admin (ADR-0094/0095). Acts as "owner"/"publisher" in most tutorials. | `tell-me-a-joke` (copy), `tell-me-a-secret` (copy) | Eats his own cooking — the platform describing itself. |
| **Noor** | `noor` | Second tech builder. Used in multi-partner scenarios. | `tell-me-a-joke` (copy), `tell-me-a-secret` (copy) | The smallest mini-collective, building with the tools they build. |
| **Sam** | `sam` | Project coordination. Owns the contractor rolodex and the durable associates. | `project-management` (project-scoped) | "One platform, and the people I actually work with" (Journey 7). |
| **Priya** | `priya` | Gardening. The non-technical design constraint and the **identity-moment star**. | `gardening-guidance` (open) | Her agent answers Sam's "my tomato leaves keep turning yellow" while she's offline (Journey 1). |
| **Marcus** | `marcus` | Events & catering. The **bellwether** + evangelist. One open agent, one locked down. | `event-planning` (open), `private-events` (denied) | The live permission demo: the request that reaches event planning is denied against private events (Journey 2). |
| **Jo** | `jo` | Translation. Stress-tests guidance-vs-advice. | `translation-guidance` (`consultant`-classified) | General phrasing help flows free; certified translation routes to Jo as a paid engagement (Journey 8). |

### Associates (durable network members, ADR-0077 — no Keycloak login)

Brought on board once, pulled into work repeatedly. They are `partners` rows with a
`network_membership` edge at `tier='associate'` — exactly what an invite-accept
(ADR-0048/0069) leaves behind. They sign in via a member session token, not a password.

| Associate | Username | Introduced by | Role in the story |
|-----------|----------|---------------|-------------------|
| **Alex** | `alex` | Sam | Looks after the budget for the riverside renovation (Journey 4). |
| **Ravi** | `ravi` | Sam | Graphic designer; later founds the next collective (Journey 9). |
| **Hana** | `hana` | Marcus | Venue coordinator for the events side. |

### Contractor cards (rolodex contacts, ADR-0077 — not users)

A Partner's private contact card: name, skills, contact. No identity, no
credentials, no ACLs. Curated as a workspace feature (Journey 5). Availability
lives on the [Schedule spine](./schedule-spine.md) once a card is brought on
board — a card by itself has no partner identity to schedule against.

| Card | On whose rolodex | Skills |
|------|------------------|--------|
| **Dev Sharma** | Sam | Photography, event coverage, print |
| **Priti Nair** | Sam | Sound, lighting, PA hire |
| **Tom Beckett** | Sam | Furniture hire, marquees, delivery |
| **Owen Pryce** | Marcus | Floristry, table styling, seasonal planting |

### Seeded agents

| Agent | Owner | ACL |
|-------|-------|-----|
| `tell-me-a-joke` | Kai | `open=full` — anyone authenticated |
| `tell-me-a-secret` | Kai | `open=denied` — only Kai via owner-override |
| `concierge` / `onboarding-guide` | Kai | `open=full` — the collective's front door + onboarding |
| `gardening-guidance` | Priya | `open=full` — the identity-moment agent |
| `event-planning` | Marcus | `open=full` — shared openly |
| `private-events` | Marcus | `open=denied` — locked down by design (access-control demos) |
| `translation-guidance` | Jo | `open=full`, classified `consultant` (advice routes to Jo) |
| `project-management` | Sam | `open=denied` — shared per-project via project shares |

### Living-collective tissue (so Dashboard/Discover/Network aren't empty)

- Three answered goodwill **questions** across Partners (incl. the Journey-1 tomato-leaf ask
  to Priya's agent), with past timestamps so they never collide with the e2e question deltas.
- A **forum thread** opened by Marcus in the seeded `general` forum.
- The **riverside-renovation** project now holds its real cast — Sam (owner), Noor, Marcus,
  Jo, Alex — plus Sam's project-management agent acting in it.
- A **store** ("Riverside plans") in Sam's workspace with two link items, bound to the
  renovation project so its members can read it.

## Prerequisites & running

Boot the full stack:

```bash
make dev
```

Run every tutorial's E2E twin:

```bash
make test-e2e
```

Run a single twin by its script number:

```bash
make test-e2e-01
```

Check that `order.yaml` matches the actual tutorial files (also runs in CI):

```bash
make docs-check
```

See [Manual Test Plan](./manual-test-plan.md) for the full index of test IDs.
