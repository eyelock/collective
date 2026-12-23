---
name: collective-dev
description: Day-to-day knowledge for working in the Collective monorepo — service topology, ports, personas, the engagement-level spectrum, where the ADRs live, how to run a single tutorial, and how work is tracked (GitHub Issues, milestones, the roadmap board). Load this when starting an implementation/debugging session on Collective, or when filing, triaging, or milestoning an issue.
metadata:
  last-verified: "2026-06-24"
  audit-issue: "317"
---

# Collective — dev primer

## Service topology

| Service | Lang | Port | Purpose |
|---|---|---|---|
| gateway | Go | 7100 | JWT validation + ACL resolution + agent invocation + outbox writes |
| registry | Go | 7101 | Agents, ACLs, workspaces, RBAC, partners |
| concierge | TypeScript | 7200 | MCP discovery + brokerage (the agent-facing client surface) |
| meter | Go | 7300 | Projects interactions → usage_aggregates; computes true cost per key-source (ADR-0117 ledger / 0118 distribution / 0119 BYOK) |
| notifier | Go | 7400 | Projects interactions → per-Partner notifications |
| web | Go (htmx + Basecoat) | 7500 | Server-rendered UI for non-technical Partners (Basecoat per ADR-0124; was Pico) |
| logger | Go | (no port) | Drains outbox → interactions |

Postgres on 5432, Keycloak on 8080. `make dev` brings the whole stack up under mprocs.

## Personas (seed users, all password `dev`)

| Username | UUID suffix | Role | Why they exist |
|---|---|---|---|
| `kai` | `…0001` | Owner of `tell-me-a-joke` and `tell-me-a-secret` agents | The "agent author" persona |
| `sam` | `…0003` | General Partner, owns `sam` workspace | The "everyday Partner" persona |
| `noor` | `…0002` | Third Partner, useful for ACL/role boundary tests | The "co-admin" persona |
| `priya` | — | Non-technical Partner | The "web-only user" persona (no CLI work) |

Test scripts acquire tokens via `acquire_token <username> dev` in `tests/e2e/lib.sh`.

Default collective seed: `c0` with fixed UUID `0c000000-0000-0000-0000-000000000000`.

## Engagement-level spectrum

The spectrum has **five levels**. Four are values of the `engagement_level` field on a `/v1/interactions` call; the fifth (`consultancy`) is a deeper engagement captured through its own path, not an interact value. Each implies different routing, notifier behaviour, and audit shape:

- `assistant` (default) — synchronous request/response. Used for canned + LLM agents.
- `probe` — capability probe. Returns `can_handle` not the actual result. No tokens billed if LLM.
- `question` — async, human-to-human via inbox. Notifier emits `question_received` to owner.
- `review` — multi-turn thread. Notifier emits `review_opened`/`turn`/`resolved`. ADR-0020.
- `consultancy` — the deepest level: sustained, paid engagement. **Not** a valid `/v1/interactions` `engagement_level` (the gateway rejects it there); it's captured as a depth-transition out of `review` via consultancy-intent (ADR-0044/0030) and becomes a project (ADR-0073/0077).

## Architecture cheat sheet (read on demand)

- Overview: `docs/architecture/overview.md`
- ADR index: `docs/architecture/adr/INDEX.md` (~166 ADRs and growing — read the index; never cite a count from memory)
- The 5 ADRs you'll cite most:
  - **0012** — Postgres outbox event substrate
  - **0014** — Multi-collective tenant isolation in code
  - **0015** — RBAC permission slugs (not role names)
  - **0019** — ACL audit snapshots (before/after JSONB)
  - **0023** — htmx server-rendered web (the look later moved to Basecoat — ADR-0124)

## Running things

| What you want | Command |
|---|---|
| Boot the full stack | `make dev` |
| Boot infra only | `make dev-infra` |
| Build everything | `make build` |
| All unit tests | `make test` |
| All E2E tutorials | `make test-e2e` |
| One E2E (by number or `W0`) | `make test-e2e-11` |
| Reset transient tables | `make test-reset` |
| psql shell | `make psql` |
| Tail interactions | `make interactions` |
| Per-(user,agent) usage | `make usage` |
| Serve docsify | `make docs` |

The CLI: `make install-cli` installs `collective` to `~/.collective/bin/`. Verbs: `interact`, `inbox`, `workspace`, `acl`, `access`, `review`, `consultancy`. Use `-h` on any verb.

## Code quality (formatting + lint) — enforced

Formatting and lint are gated in CI (the `format + lint` job, required by branch protection) and by a pre-commit hook. **Always run `make fmt` before committing** — it's the single formatter for the whole repo.

| What you want | Command |
|---|---|
| Format the whole repo | `make fmt` (Go: `goimports` + `gofmt -s`; TS/CSS: prettier) |
| Check formatting (no write) | `make fmt-check` (what CI + the hook run) |
| Lint | `make lint` (golangci-lint per Go module + `tsc --noEmit` per TS package) |
| Local CI rehearsal | `make check` (fmt-check + lint + test) |
| Install the pre-commit hook | `make hooks` (runs `make fmt-check` on commit) |

- Go lint config is `.golangci.yml` (errcheck, govet, ineffassign, staticcheck, unused). **Fix violations at the source — never `//nolint`.** The idiom for an intentionally-ignored error is `_ = x()` (e.g. `defer func() { _ = resp.Body.Close() }()`), not a suppression comment.
- **`html/template` files and markdown are out of prettier's scope** (no robust Go-template formatter) — see `.prettierignore`. Don't try to auto-format templates.

## Issue tracking & roadmap

Work is tracked in **GitHub Issues + Milestones + the "Collective Roadmap" board**
(`eyelock` project #2) — **not** in bespoke tracker docs (they drift out of sync; don't
create one). Use `gh`, never the GitHub
MCP tools.

- **Found a bug or gap you're not fixing now?** File it immediately (`gh issue create`) —
  don't bury it in a `// TODO` or a commit message. Search existing issues and recent
  merges first, so you don't dupe or re-file something a merged PR already fixed.
- **Label** with the primary type — `bug` or `enhancement`.
- **Title = conventional-commit format, for both issues and PRs:** `type(scope): summary`
  (`feat(gateway): …`, `fix(infra): …`, `docs(release): …`) — the same `type(scope)`
  vocabulary as commit messages, so an issue reads as the change it asks for and its PR can
  reuse the title. For an **open-ended design question logged for a future milestone** —
  a scoped exploration whose outcome isn't a decided feature/fix yet — use
  **`investigate(scope): …`** (e.g. `investigate(release): channel-aware release
  announcement under the two-channel split`). It signals "explore this, outcome unknown"
  rather than a committed change.
- **Milestone = a release commitment, not a `[vX.Y]` title prefix:** `v0.5` gates
  general use (must be done before general use); `v0.6` is
  committed-next; **no milestone** = real but uncommitted. When unsure, leave it
  unmilestoned and flag the maintainer — don't guess a release.
- **Close the loop:** `Closes #N` in the PR body; close an issue a merged PR already
  fixed with a comment citing that PR — never silently.

**Before filing, triaging, milestoning, or closing an issue, read
[`references/issue-tracking.md`](references/issue-tracking.md)** for the label taxonomy,
the milestone table, the exact `gh` recipes (create / board-add / set-milestone /
close-with-PR), and the dedup checklist.

## Template agents (ADR-0095)

A template agent is a collective-owned agent (`is_template=true`) copied into
every new partner's workspace at creation — theirs to edit freely from then
on. **There is no toggle to mark an existing agent as a template.** The only
write path: create it normally (partner-owned) → nominate it
(`POST /v1/agents/{id}/ownership-transfers`, `is_template: true`, or the agent detail
page's Promote tab) → a collective admin approves at `/nominations`. That
approval is what flips `owner_scope='collective'`/`is_template=true`.

- **Copy-on-create only — no resync.** Editing the template changes what
  future partners receive; existing copies are never touched, and nothing
  pushes an update into them. Backfilling an existing partner who's missing
  a template copy is a separate, additive-only admin action
  (`POST /v1/partners/{username}/seed-templates`) — not a resync.
- **Can't pre-set partner-owned fields.** Anything requiring `owner_partner`
  (e.g. the Schedule spine's `schedule_grant`) is structurally impossible on
  the collective-owned template row — each partner must set it explicitly on
  their own copy after seeding.
- **`.agents/plugins/collective-starter/agents/*.md` is a different thing
  entirely** — Claude Code dev personas, not in-product template agents.

**Before creating or promoting a template agent, read
[`references/template-agents.md`](references/template-agents.md)** for the
full nominate/approve procedure, file:line references, and the historical
migration-authored path (still mechanically valid, no longer the recommended
one).

## Reusable UI components

### @mention typeahead (`data-mention`)

Any `<textarea data-mention>` gets a live autocomplete dropdown of collective members and agents when the user types `@`. The JS is wired globally in `base.html` (lines ~132–227); the candidates come from `GET /mention-candidates` (`handlers_mentions.go`), fetched once and cached per page.

**To enable on a new textarea:** add `data-mention` — that's it. No JS changes needed.

**Concierge-specific behaviour:** when the submitted text starts with `@agent-name`, `handleConciergeAsk` calls `resolveAtMention`, which looks the name up in the registry and sets `ConciergeTarget` — same as clicking "Ask this agent" in Discover. The `@token` is consumed before the message is sent. Agents are addressed by **owner-qualified name** (ADR-0127), so resolution disambiguates by owner when a bare agent name is ambiguous across owners.

**Candidate shape:** `{handle: string, kind: "member"|"agent"}`. Agent records also carry `agent_id` if added to `mentionCandidate` (currently only `handle`+`kind` are returned).

**CSS classes:** `.col-mention-menu`, `.col-mention-kind`, `.is-active` (all in `collective.css`).

## Service-addressing convention (ADR-0155)

Every service has up to three env-var roles — they collapse to `localhost:<port>` in dev:

| Role | Pattern | Purpose |
|---|---|---|
| Bind port | `<SERVICE>_PORT` | Port the service binds |
| Peer URL | `<SERVICE>_URL` | Internal mesh address, used by other services |
| Public URL | `<SERVICE>_PUBLIC_URL` | Externally-reachable address embedded in things that leave the system |

**GATEWAY_PUBLIC_URL is security-critical:** it becomes the `iss` claim in every collective-signed JWT. Partner runtimes fetch `{GATEWAY_PUBLIC_URL}/v1/.well-known/jwks.json` to verify tokens — if the URL doesn't resolve from the verifier's network, partner-runtime dispatch fails silently. Always set it to the URL external callers can reach.

**MCP adapters** (`mcp-stdio`, `collective-mcp`) prefer `CONCIERGE_PUBLIC_URL` / `METER_PUBLIC_URL`, falling back to `CONCIERGE_URL` / `METER_URL`. This lets an operator separate the internal mesh from what MCP clients are told to use without breaking single-host deploys.

Full variable catalog: `docs/runbooks/lifecycle/secrets-setup.md §E`.

## List-pagination convention (ADR-0139)

Every collection endpoint paginates one way: body stays a **bare array**, the next page rides an
RFC 8288 `Link: <…>; rel="next"` header — **`rel="next"` present = more rows** (there is no
`has_more` field). Query contract: `?limit=N` (default 50 / max 100) + opaque `?after=<cursor>`;
`?sort=-field` (allowlisted, always an `id` tiebreaker); allowlisted named filters with
`collective_id` server-enforced. The `next` URL is opaque — offset vs keyset is an endpoint's own
choice, swappable later.

Use the `libs/svcclient` helpers, never hand-roll: single-page read (web stamps `next` onto an HTMX
"Load more") vs **`ListAll`** (auto-follows to exhaustion). **Background/internal consumers that need
every row must use `ListAll`** or they silently stop at page one. Keyset for append-only firehoses
(interactions, inbox, tickets, usage, audit); offset OK for small bounded lists. **Totals** = opt-in
`X-Total-Count` header (never body, never on `Link`), only where `COUNT(*)` is cheap; never on
firehoses. Full contract: ADR-0139.

## Config & settings storage — where a new knob goes

Four patterns exist; pick by **scope** (who it's about) and **access model** (who
reads/writes it), not by habit. Choosing wrongly leads to unrelated columns piling
up on a table — see ADR-0175.

| Scope | Access model | Store | Notes |
|---|---|---|---|
| Per-partner, personal | Self-only/sovereign (no admin override) | `partner_preferences` (JSONB KV, ADR-0080) | UI/session state that follows the person: dismissals, filter defaults, drawer state. Add a key in `prefSpecs` (registry) — no migration. |
| Per-collective, tenant-wide | Admin-write (`integration:manage`), member-read | `collective_settings` (JSONB KV, ADR-0175) | The default for a new collective-wide knob. Add a key in the allowlist — no migration. **Use this, not a new `collectives` column**, unless the value needs a real FK/CHECK the DB must enforce. |
| Platform-wide, cross-collective | Admin-write, member-read | **No generic store — don't build one.** | Only one platform-wide value exists (`llm_models.is_platform_default`, ADR-0151), built as a typed column on purpose. ADR-0150 is explicit: don't build a generic `platform_settings` for a single consumer — wait for a second genuinely platform-wide, freely-typed value before generalising. |
| Domain-coupled config (FK/CHECK-dependent) | Varies | Its own dedicated table (e.g. `schedule_settings`, `concierge_settings`) | Keep dedicated when the value needs a real database constraint or is joined in a hot query — JSONB loses that. Don't reach for `collective_settings` here just for consistency. |

Adapter-specific credential/config bags (`integrations.config`) are a different thing
entirely — heterogeneous by design, not a settings store; leave those alone.

**Rule of thumb:** a new per-collective knob with no FK/CHECK dependency → `collective_settings`.
A new per-partner UI preference → `partner_preferences`. Anything else → read ADR-0175 first.

## Common gotchas

- **Logger drain is 500ms** — any E2E checking `interactions` immediately after a gateway call must `sleep 2` first.
- **Stacked PRs / multi-PR workstreams** — never open N sibling PRs against develop; build them as a git-spice stack on one integration branch (fast-lane CI per slice, full E2E once at the consolidation PR — ADR-0176). Load the `collective-stacking` skill BEFORE the first PR of any workstream spanning more than ~2 PRs.
- **Tutorials are first-class** — every capability that lands needs its tutorial chapter in the same commit/PR.

## When in doubt

Read the file. Don't recall the schema, read the goose migrations in `tools/migrate/migrations/` (`00001_baseline.sql` is the snapshot; later timestamped files are the deltas — ADR-0053). To change the schema, add a migration with `make migrate-create NAME=<desc>`; never edit the baseline. Don't recall the HTTP shape, read `docs/protocol/api.md` or the relevant handler in `services/`.
