# ADR-0167 — Concierge knows the user: bio-seeded identity + progressive live context

**Status:** Proposed
**Implementation:** Design-only — no build agreed
**Date:** 2026-07-05
**Builds on:** ADR-0061 (Concierge tool-use — "the model's knowledge is exactly what tools return"), ADR-0058 (Concierge front door), ADR-0047 (single-actor model — contractors/associates/partners are all rows in `partners`), ADR-0160 (the intern loop — the Concierge's standing per-user attention model this complements), ADR-0133/0158 (Skills IDE Silver-tier "Improve description" — the on-demand LLM-assist pattern this reuses)
**Relates:** ADR-0159 (eval-proven smart model routing — another Concierge-surfaced capability, orthogonal axis)

---

## Context

Today the Concierge has no standing knowledge of the person talking to it. `runChatLoop` (`services/concierge/src/chat.ts`) sends a static system prompt plus whatever the MCP tool catalogue returns *if the model thinks to call a tool*. There is no bio, no profile, no "here's what's going on with you right now." ADR-0061's own framing — the model knows exactly what tools return — is correct as a *transport* principle but currently means the Concierge starts every conversation as a stranger.

`contractor_profiles` (keyed generically on `partner_id`, not gated by role — ADR-0047) already holds a `bio TEXT` field for any Partner/Associate/Contractor. Nothing today reads it into a Concierge conversation.

The main risk is over-building. Front-loading a user's entire world (bio + every open project, task, review, consultancy) into every system prompt bloats and stales fast — by turn 10 half of what was injected up front is already wrong. The design needs to separate what's cheap/stable enough to always inject from what should be discovered on demand.

## Decision (proposed shape)

### 1. A graded fallback for the always-on identity primer

Every Concierge conversation gets a short identity section injected into the system prompt, sourced with this fallback:

1. If the Partner has set a **custom Concierge system prompt**, inject that.
2. Otherwise, inject their **raw bio** (`contractor_profiles.bio`) as-is — no summarisation, no extra moving parts.

**This lives in a new dedicated table, `concierge_settings` (`partner_id UUID PRIMARY KEY REFERENCES partners(id)`, `system_prompt TEXT`)** — not bolted onto `contractor_profiles`. Bio (`contractor_profiles.bio`) is marketplace-facing — "how Partners who list you in their network see you," per the existing `/profile` page copy. The Concierge system prompt is a different concern — "how the Concierge should treat me" — and a natural future home for other Concierge-specific per-partner settings (e.g. ADR-0160's per-user autonomy dial, if that lands). Reflected in the Web UI too: a new **"Concierge" tab** on `/profile`, alongside the existing Profile / API tokens / Data & Privacy / Integration identities tabs — not a new field jammed into the existing Profile tab.

Tier 2 is not a dumb copy of the bio — it is reached via an **"Improve" / "Import from bio" action that reuses the Skills IDE Silver-tier pattern** (`services/gateway/skill_silver_improve.go` `handleImproveDescription`, htmx flow in `services/web/templates/skill_editor.html`):

- User-triggered only, on a button click — never automatic on save.
- Makes one metered LLM call (via the standard `resolveLLM` tiering, floors to the cheap default model, `claude-haiku-4-5`, same as the Skills IDE case) to draft 2–3 candidate system-prompt distillations of the current bio.
- **Candidates are shown unranked** — unlike the Skills IDE version, there is no trigger-judge equivalent here. Skill-description ranking has an objective yardstick (does this description match the skill's trigger examples); "is this good Concierge steering text" is a taste call by the one person it's about, with no dataset to score it against. A second LLM call to "judge" the candidates would just dress up an opinion as a score, so it's deliberately not done. Candidates render as plain suggestion cards in generation order; the Partner picks one (optionally edits it) before it's saved as the custom system prompt. Nothing is overwritten silently.
- This is a one-time seed, not a live sync — editing the bio afterward doesn't touch an already-set custom prompt, and vice versa. The Partner can always re-run "Improve" to regenerate candidates from the current bio.

So the true zero-effort floor is still the raw bio (Partner does nothing → raw bio injected), but the *intended* path for anyone who cares about quality is one click away, with real distillation quality, without the cost/risk of doing that distillation silently on every save.

Scope: any row with a `contractor_profiles` entry — Partners, Associates, Contractors alike, matching how the table already works today. This is a usage-concentration expectation (most usage will be Partners), not an access restriction — Concierge access is unchanged.

### 2. Progressive discovery via one drill-down tool

**Decision: one tool, `my_context`, with an optional `area` parameter** — not a family of granular per-area tools. This is a deliberate outlier in catalogue shape (`discover`, `list_members`, `inbox`, etc. are all single-purpose) — accepted because it directly matches the "summary first, drill in only if needed" behaviour we want, at the cost of a schema/description that has to convey parameter-dependent behaviour instead of one job per tool.

Two call shapes:

- **No argument → cheap summary pass.** Counts/highlights only (e.g. "3 open tasks, 1 review awaiting your reply, 2 active consultancies"), fanned out across whichever backend services own each area (registry for tasks/projects, the review service, the consultancy service) as cheap count/list-head queries — not full records.
- **`{"area": "tasks" | "projects" | "reviews" | "consultancies"}` → full detail for just that one area**, hitting only the one backend it needs.

This keeps ADR-0061's principle intact for everything *except* the identity primer: live, volatile state is discovered on demand, not pushed. The model decides when it needs more than the summary, the same way it already decides when to call `discover` or `inbox`.

### 3. `my_context` gets its own short-TTL cache — the harness holds state the raw API calls don't

Concierge chat requests are stateless (`services/concierge/src/chat.ts:260-345` — full message history sent per request, fresh MCP *client connection* per request, nothing persisted per-conversation). But that client connects to `adapters/collective-mcp` (port 7201), which **is a standing, long-running process shared across all requests** — the tool execution itself, not the per-request chat handler, is where durable state actually lives. This ADR treats that as a real place to hold state: a harness is not just a pass-through of API calls, it's allowed to remember things the raw calls don't, as long as it's honest about staleness.

Decision:

- An **in-memory cache inside `adapters/collective-mcp`** for `my_context` results, keyed by `partner_id` (+ `area` for drill-down calls), independent of any single request/conversation.
- **TTL ~10 minutes by default, but tunable per Partner.** `concierge_settings` gains a `context_cache_ttl_seconds` column (default 600), editable on the same **"Concierge" tab** on `/profile` as the system-prompt config. A Partner working on something volatile can drop it toward zero (effectively no caching); a Partner who doesn't care about minute-level freshness can push it higher to save on backend load. `my_context`'s cache lookup reads this per-partner value instead of a hardcoded constant.
- No active invalidation on writes (no pub/sub, no cache-bust on task/review/consultancy mutation) — the TTL is the entire staleness story for v1. Simpler than event-driven invalidation, and a Partner-chosen staleness bound is an acceptable trade for this kind of summary/drill-down data.
- If Concierge ever runs multiple replicas, each replica's cache is independent (no shared cache backend for v1) — acceptable, since the TTL bound holds either way and correctness never depends on cross-replica consistency here.
- **Belt-and-braces: also dedupe within a single request's tool loop.** The tool loop (`chat.ts:304-333`) doesn't currently memoize any tool call — if the model calls `my_context` twice in one turn (same args), the second call should hit the process-level cache from above rather than the backends again; this falls out of the cache for free once it exists; no separate mechanism needed.

### 4. Explicitly not in this draft

- No automatic/silent distillation — the LLM-assist step is always an explicit button click, never triggered on bio save.
- No live-sync between bio and custom system prompt after the initial import/improve.
- No change to who can reach the Concierge.
- No event-driven cache invalidation for `my_context` — the TTL is the entire staleness mechanism for v1.
- No collective-wide or platform-wide TTL default override — the per-Partner setting on `concierge_settings` is the only knob; the 600s default is a code constant, not itself configurable at a higher scope.

## Consequences

- New table (`concierge_settings`), one new migration.
- New MCP tool + registration in `adapters/mcp-tools`.
- Concierge system-prompt assembly (`services/concierge/src/chat.ts`) gains a per-request lookup of the Partner's `concierge_settings` row (falling back to `contractor_profiles.bio` if absent/empty) — a new read on every conversation start, not per-turn.
- Web UI gains a new **"Concierge" tab** on `/profile` (alongside Profile / API tokens / Data & Privacy / Integration identities) with an editable system-prompt field, a cache-TTL setting, and an "Improve"/"Import from bio" action, plus a new gateway endpoint mirroring `POST /v1/skills/{id}/description/improve` (e.g. `POST /v1/partners/{id}/concierge-settings/improve`).
- One new metered LLM call per "Improve" click (cheap-tier, user-initiated, same cost profile as the existing Skills IDE feature) — not a per-save or per-conversation cost.
- The identity primer's quality is bio-quality by default, distilled-quality one click away — no attempt is made to force distillation on anyone.
- The Concierge process gains its first piece of standing, cross-request state (the `my_context` cache) — a new kind of thing to reason about in an otherwise fully stateless service, though scoped narrowly (one cache, one TTL, no invalidation logic to get wrong).

## Open questions

None outstanding — all decisions below have a chosen shape. Revisit if real usage surfaces something the design didn't anticipate (see Sequencing).

## Alternatives considered

**Identity primer content**
- **Raw bio only, no distillation path.** Cheapest, zero extra infra, but a Partner who writes a 2000-word bio blows up every system prompt with it, with no better option offered.
- **Automatic LLM-distillation on every bio save**, cached alongside it. Keeps the primer short regardless of what a Partner writes, but costs an LLM call on every save (even typo fixes) and creates a "why did my summary say that" surface with no review step before it goes live.
- **On-demand "Improve" action reusing the Skills IDE Silver-tier pattern, as chosen.** Same distillation quality as automatic, but user-triggered and review-gated (candidates, not overwrite) — matches a pattern already shipped and metered, and the cost only lands when a Partner actually wants better steering text.
- **Structured fields instead of free text** (skills list, current focus, one-liner) rendered into a template. Most predictable size, but a bigger schema/UI lift and loses the free-form voice a bio has.

**Ranking the "Improve" candidates**
- **Unranked, as chosen.** Plain cards in generation order, Partner picks by eye. Matches reality: there's no objective yardstick for "good Concierge steering text" the way there is for skill-description trigger matching.
- **Reuse the Skills IDE trigger-judge pattern.** Doesn't transfer — that judge scores against real trigger examples; there's no equivalent eval corpus for personal steering text.
- **A second LLM call to "judge" the candidates** on made-up criteria (clarity, distinctiveness, tone). Rejected — dresses up an opinion as a score, the same trust problem as silent auto-distillation wearing a badge.
- **Cheap heuristic ordering** (e.g. shortest-first). Purely cosmetic, not a real ranking — not worth the code for the value it adds.

**Custom system prompt vs single field**
- **Single fallback field, as chosen** (custom prompt overrides bio, else bio used directly). Simple mental model, and matches the intended behaviour.
- **Layered/composable prompt** (bio always injected + optional custom *addendum* on top, rather than override). More expressive but two things to keep in your head instead of one, and unclear precedence if they conflict.

**Where the field lives**
- **Add a column to `contractor_profiles`, reusing the existing table/store.** Zero new infrastructure, but deepens the existing naming confusion (a table called `contractor_profiles`, applying to all Partners/Associates/Contractors, now also holding Concierge steering config on top of marketplace bio/availability/skills).
- **New dedicated `concierge_settings` table + new "Concierge" tab on `/profile`, as chosen.** Separates "marketplace-facing bio" from "how the Concierge should treat me" as genuinely different concerns, and gives ADR-0160's per-user autonomy dial (if it lands) a natural home instead of more unrelated columns on `contractor_profiles`. Costs one more table/store/handler than reuse would, but the UI already wanted a dedicated tab, which settled it.
- **Rename `contractor_profiles` to something generic** (e.g. `partner_profiles`) to fix the naming debt directly. Out of scope here — touches every existing Go reference and e2e test for a naming fix unrelated to this feature; a separate piece of work if ever done.

**Live-context tool shape**
- **One tool (`my_context`) with an optional `area` parameter, as chosen.** No-arg call is a cheap cross-area summary; `{"area": ...}` drills into full detail for one area. Deliberately an outlier vs. the catalogue's otherwise single-purpose tools, accepted for the direct summary→drill-down match.
- **Granular per-area tools** (`my_projects`, `my_tasks`, `my_reviews`, `my_consultancies`). More tool-catalogue clutter today, but each tool can have a tighter, more specific schema and description, which may help model tool-selection accuracy at scale. Rejected for now — revisit if usage data shows the parameter-dependent schema confuses tool selection.
- **Always-inject a live-state summary** (same treatment as the bio). Rejected — this is exactly the "front-loaded context that fades" problem; a live-state snapshot is stale within a few turns in a way a bio isn't.

**Caching of live context**
- **No caching at all.** Simplest, always correct, but re-queries three-to-four backend services on *every single turn* of an active conversation — wasteful for data that rarely changes minute-to-minute, and doesn't guard the same-turn double-call case at all.
- **Session-scoped cache modelled on `session.Prefs`/`session.PrefsLoaded`** (`services/web/session.go`). Doesn't actually apply here — that pattern relies on a persistent session object across many requests, which Concierge doesn't have (chat is fully stateless per request, `chat.ts:260-345`). Ruled out as a category error, not just a worse option.
- **Process-level in-memory cache, keyed by `partner_id`(+`area`), as chosen.** Doesn't need a per-conversation object — it lives for as long as the Concierge process does, which is the thing that's actually persistent here. Bounded staleness instead of perfect freshness, in exchange for not hammering backend services every turn. Also incidentally solves the same-turn double-call case for free, since a repeat call within the TTL window just serves from cache.
- **Event-driven invalidation** (bust the cache the moment a task/review/consultancy changes) instead of a TTL. More precise, zero staleness window — but requires wiring cache-busts into every mutation path across registry/review/consultancy services, a much bigger lift than a TTL for a first version. Deferred; revisit if the chosen TTL approach proves too stale in practice.

**TTL: fixed vs Partner-tunable**
- **Fixed constant (e.g. 10 minutes for everyone), simplest to build.** One number to reason about, no new setting to store or expose, but doesn't let a Partner working on something volatile (or someone who doesn't care about freshness at all) adjust the tradeoff to their own situation.
- **Per-Partner tunable, as chosen.** `concierge_settings.context_cache_ttl_seconds` (default 600), editable on the same "Concierge" tab as the system prompt. Slightly more surface (one more column, one more form field, `my_context`'s cache lookup reads a per-partner value instead of a constant), but turns a one-size-fits-all guess into a setting the person affected actually controls.
- **Collective-wide or platform-wide default override**, layered above the per-Partner setting. Not pursued — no clear need surfaced for an operator-level knob here, and it would be one more layer to reason about (partner setting vs collective default vs platform floor) for a cache TTL that isn't safety- or cost-critical the way, say, LLM model tiering is.

## Sequencing

This ADR is nearer-term relative to ADR-0160 (the intern loop) — it needs no new autonomy dial, no new agent-seeding path, and no schedule spine. It could land independently: schema field + MCP tool + system-prompt assembly change + a small Web UI addition. ADR-0160's "standing per-user attention model" is a natural consumer of the same `my_context` tool once it lands, but this ADR does not depend on ADR-0160 landing first.

## Implementation slices

Four slices, ordered by dependency. S1 blocks S2 and S4; S3 is independent of S2/S4 and can run in parallel once S1 lands.

### S1 — Schema + store (registry) — **S**

- New migration `tools/migrate/migrations/<ts>_concierge_settings.sql` (goose format, modelled on `20260702130000_external_skill_import.sql`): `CREATE TABLE concierge_settings (partner_id UUID PRIMARY KEY REFERENCES partners(id), system_prompt TEXT, context_cache_ttl_seconds INT NOT NULL DEFAULT 600, updated_at TIMESTAMPTZ NOT NULL DEFAULT now())`, symmetric `Down`.
- New `services/registry/concierge_settings_store.go`, modelled directly on `profiles_store.go` (11-72): a `conciergeSettingsView` struct, a `conciergeSettingsStore` interface (`Get`/`Upsert`), `pgxConciergeSettingsStore` implementation. `Get` should also pull `contractor_profiles.bio` in the same query (or a second cheap query) so callers get "effective primer" (custom prompt if set, else bio) in one round-trip rather than making S2 do two lookups.
- New `services/registry/concierge_settings.go` handlers (`handleGetConciergeSettings`/`handlePutConciergeSettings`), routed in `main.go` alongside the existing profile routes: `GET`/`PUT /v1/partners/{username}/concierge-settings`.
- **Done when:** a Partner's concierge settings can be read/written via the registry API, with bio fallback baked into the read path, and a migration + rollback both apply cleanly.

### S2 — Concierge identity-primer wiring — **S**, depends on S1

- `services/concierge/src/chat.ts`: before assembling the system prompt (near `CONCIERGE_SYSTEM_PROMPT`, chat.ts:32-60), add one call to the new registry endpoint (using the caller's bearer token, same pattern as the existing forwarded-token calls) to fetch the effective primer text, and append it as a system-prompt section.
- **Done when:** a live chat request shows the Partner's bio (or custom prompt, if set) reflected in the Concierge's behavior/responses, with no primer call when the lookup fails (fail-open to today's stranger behavior, not fail-closed on the whole conversation).

### S3 — `my_context` MCP tool + cache — **M**, depends on S1 (for TTL setting) only

- New tool in `adapters/mcp-tools/src/tools.ts`, following the `registerTool(name, {title, description, inputSchema}, handler)` shape used by `discover`/`inbox` (tools.ts:135, 198): `my_context` with an optional `area` enum (`"projects" | "tasks" | "reviews" | "consultancies"`).
- Handler fans out to the relevant backend(s) — registry for tasks/projects, review service, consultancy service — cheap count/list-head queries for the no-arg summary, full detail for a given `area`.
- New cache inside `adapters/collective-mcp/src/index.ts` — there's no existing generic TTL-cache utility (only the unrelated per-session `sessions` Map at index.ts:61-68), so this is a small new module: a `Map<string, {data, expiresAt}>` keyed by `partner_id`+`area`, TTL read from the Partner's `concierge_settings.context_cache_ttl_seconds` (fetched once per cache-miss alongside the primer lookup, or cached itself with a short local TTL to avoid a settings round-trip on every call).
- **Done when:** calling `my_context` twice within a Partner's configured TTL window returns the cached result (verifiable via a log line or timestamp in the response) without hitting the backend services twice; a third call after TTL expiry does hit them again.

### S4 — Web UI "Concierge" tab — **M**, depends on S1

- New tab on `/profile` (`services/web/templates/profile.html` + a new template partial), alongside Profile / API tokens / Data & Privacy / Integration identities: system-prompt textarea, TTL number field (seconds or a minutes dropdown), save action hitting S1's `PUT /v1/partners/{username}/concierge-settings`.
- "Improve"/"Import from bio" button + fragment, modelled directly on `services/web/handlers_evals.go:186` (`handleImproveDescriptionWeb`) and `skill_editor.html:1244-1476` — POSTs to a new gateway endpoint `POST /v1/partners/{id}/concierge-settings/improve` (mirroring `services/gateway/skill_silver_improve.go`'s `resolveLLM` + one metered LLM call), renders 2-3 unranked candidate cards, "Use this" fills the textarea without saving.
- **Done when:** a Partner can view/edit their custom prompt and TTL, click Improve, see candidates, pick one, and save — all visible in the running web UI.

**Suggested build order:** S1 first (unblocks everything). S2 and S4 next, in parallel (both only need S1's registry endpoint; S2 is a Concierge-side change, S4 is a Web-side change, no shared files). S3 last or in parallel with S2/S4 — genuinely independent once S1's TTL column exists.
