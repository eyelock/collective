# ADR-0157 — HTTP API path conventions

**Status:** Accepted
**Implementation:** Partial, phased (see §Enforcement). This ADR establishes the standard and lands a lint gate that enforces the two mechanically-decidable rules (S3, S4) against every *new or changed* route, with today's existing offenders grandfathered. The retroactive rename of every offender (wave-2) and the nominations 5-shapes-to-1 consolidation (wave-3) are tracked in #430 and deliberately **out of scope here**.
**Date:** 2026-07-04
**Supersedes:** an earlier unmerged draft of the same standard. This ADR keeps its rule text but narrows scope to "state the standard + lint what's lintable"; the renames are a separately-scoped, separately-landed wave.
**Relates:** #430 (0.6-closeout S3: API path-convention consolidation)

## Context

The HTTP surface (gateway, registry, meter, concierge) grew feature-by-feature
without a written path convention. Most of it — the clear majority — independently
converged on a good shape: **resource-nested plural nouns** (`/v1/agents/{id}/acls`,
`/v1/workspaces/{slug}/agents`, `/v1/billing/policy`, `/v1/usage/cost`). But a
recurring minority idiom fights it, and keeps reappearing because there was no
written rule to point at — each new endpoint pattern-matched whatever nearby
example its author happened to see, including the bad ones:

1. **Flat compound nouns** — `/v1/llm-models`, `/v1/collective-llm-default`:
   two nouns hyphen-mashed where a `parent/child` path was meant. (Already fixed
   for these two under ADR-0119's `/v1/llm/*` family — cited here as the model to
   follow, not an outstanding offender.)
2. **snake_case segments** — `/v1/agent_drafts`, `/v1/notifications/mark_all_seen`,
   `/v1/partners/{username}/deletion_requests`: a third word-separator competing
   with kebab-case.
3. **RPC-style top-level verbs** — `/v1/interact`, `/v1/answer` (gateway),
   `/v1/discover`, `/v1/broker`, `/v1/probe`, `/v1/chat` (concierge): bare actions
   at the root instead of rooted on a resource.

There is also one sprawled surface — **nominations**, reachable multiple
different ways across singular/plural and verb/noun forms — whose consolidation
is a semantic refactor, not a mechanical rename; it is explicitly wave-3, not
this ADR.

Combining the standard, the full rename and the nominations consolidation in one change would touch gateway, registry, meter, concierge, the CLI, web and every e2e chapter. That is too large to land safely, so this ADR lands the standard and its lint gate on their own, decoupled from the rename work.

## Decision

### The six path rules

| # | Rule | One-line test |
|---|---|---|
| **S1** | Plural resource collections, nested: `/v1/{collection}[/{id}[/{sub}…]]`. | Is the path a noun hierarchy, not a verb? |
| **S2** | Group siblings under a shared parent segment; `parent/child`, never `parent-child`. | Did you hyphen-mash two nouns? Split them with `/` instead. |
| **S3** | kebab-case for any multi-word segment; **snake_case is banned**. | Any `_` in a path segment? Fix it. |
| **S4** | State changes are POSTs on a resource: `POST /v1/{collection}` creates, `POST /v1/{collection}/{id}/{verb}` is an action. No bare top-level verbs. | Is the first segment a verb (`interact`, `chat`, `discover`)? Re-root it on a resource. |
| **S5** | Reserved prefixes keep their meaning: `/v1/internal/*` (service-to-service), `/v1/admin/*` (admin-gated), `/v1/me/*` (caller-scoped), `/v1/.well-known/*` (standards). | Does the prefix's access model match what it implies? |
| **S6** | Number follows kind: collections plural, singletons & mass nouns singular. | Does it take an `{id}` / sub-collection? Plural. One-per-scope? Singular. |

### Deciding the shape: three questions

1. **Collection, leaf, or namespace?**
   - **Collection** — many instances, addressable by `{id}`, **plural**:
     `/v1/agents`, `/v1/llm/models`.
   - **Singleton leaf** — one concept per scope, no `{id}`; a kebab compound is
     fine here because it names *one* concept, not two mashed collections:
     `/v1/llm/collective-default`, `/v1/billing/policy`.
   - **Namespace prefix** — groups related collections/singletons, not itself
     addressable (you don't `GET /v1/llm` any more than `GET /v1/billing`):
     `llm/`, `admin/`, `billing/`.

   Deciding test: **would this segment ever take an `{id}` or a sub-collection?**
   Yes → its own plural collection segment. No → a singular kebab leaf.

2. **Singular or plural?** Collection → plural (S6). Singleton / mass noun /
   namespace → singular.

3. **Nest it, or keep it top-level?** Nest under a parent only when the child
   *belongs to an existing instance* of that parent. A draft is a **nascent**
   agent — during drafting the agent does not exist yet (the draft *becomes* the
   agent on save) — so `agent-drafts` is a sibling of `agents`, never
   `/v1/agents/{id}/drafts`.

### Known anti-patterns on today's surface

| Offender | Fixed shape | Rule | Wave |
|---|---|---|---|
| `/v1/agent_drafts[/…]`, `/v1/workspaces/{slug}/agent_drafts` | `/v1/agent-drafts[/…]` | S3 | 2 |
| `/v1/partners/{username}/deletion_requests` | `…/deletion-requests` | S3 | 2 |
| `POST /v1/notifications/mark_all_seen` | `PUT /v1/notifications/seen` | S3 + S4 | 2 |
| `POST /v1/interact` | `POST /v1/interactions` | S4 | 2 |
| `POST /v1/answer` | `POST /v1/questions/{id}/answers` | S4 | 2 |
| `GET /v1/discover`, `POST /v1/broker`, `POST /v1/probe`, `POST /v1/chat` (concierge) | `/v1/concierge/{discover,broker,probe,chat}` | S1 + S4 | 2 |
| `/v1/consultancy[/{id}/…]` | `/v1/consultancies[/{id}/…]` | S6 | 2 |
| `POST /v1/consultancy-intent` | `POST /v1/consultancies` | S2 + S4 | 2 |
| `/v1/my-context`, `/v1/my-usage`, `/v1/my-notification-prefs`, `/v1/my-profile`, `/v1/my-workspace-defaults` (concierge) | `/v1/me/context`, `/v1/me/usage`, `/v1/me/notification-prefs`, `/v1/me/profile`, `/v1/me/workspace-defaults` | S5 | 2 |
| nominations reachable 5 different ways | split into two collections (below) | S1 + S4 + S6 | 3 |

**(amendment, added during wave-2 re-audit post ADR-0178):** the nominations
sprawl turned out to be two unrelated concepts sharing one name — FR63
partner-membership nominations (`/v1/workspaces/{slug}/nominations`,
`/v1/nominations`, already resource-nested and plural, no rename needed) and
ADR-0109 agent ownership-transfer nominations (`/v1/agents/{id}/nominate`,
`/v1/agents/{id}/nomination`, `/v1/agent/nominations[...]` — the actual "5
shapes" sprawl). Merging them behind a `kind` discriminator on one shared
`/v1/nominations` collection would hide that they have different actors and
different approval authority. Instead the transfer concept gets its own
collection, wave-3:

```
POST   /v1/agents/{id}/ownership-transfers            # offer this agent  (was POST .../nominate)
GET    /v1/agents/{id}/ownership-transfers             # this agent's transfer(s)  (was GET .../nomination)
GET    /v1/ownership-transfers                         # list (caller-scoped)  (was GET /v1/agent/nominations)
POST   /v1/ownership-transfers/{id}/{approve,decline}  # act on one  (was POST /v1/agent/nominations/{id}/…)
```

The concierge `/v1/my-*` family was also missed originally because it's
concierge-side rather than gateway — it leaks the exact same S5
reserved-prefix violation `/v1/me/*` already exists to prevent (gateway's own
`/v1/me/*` routes are already correct; only concierge's mirror is not).

None of these are renamed by this ADR. Wave-1 (this change) states the rule and
lints S3/S4 against *new* registrations; wave-2 (a follow-up PR) executes the
break-and-fix renames above one-for-one, deleting each row's grandfather entry in
`tools/api-lint.sh` as it lands; wave-3 does the nominations semantic
consolidation. Pre-1.0, renames are break-and-fix with no deprecation alias — the
only callers are first-party (web, CLI, concierge, e2e) — but that execution is
deliberately not bundled into the ADR that states the rule.

**(second amendment — wave 4, from a full-inventory appraisal after waves 2/3
landed):** rules S1–S6 test path *grammar*; a route can pass all six and still be
mis-shaped. The full 368-route inventory turned up a second tier of offenders the
grammar lint can't see, fixed as wave 4 in the same stack:

| Offender | Fixed shape | Why | Wave |
|---|---|---|---|
| six root verb-phrase namespaces: `/v1/{my-profile,my-notification-prefs,my-workspace-defaults,escalate-engagement,grant-agent-acl,invite-or-assign-role}/{propose,confirm}` + `/v1/concierge/{tool-confirm,tool-discard}` | `POST /v1/concierge/proposals/{kind}`, `POST /v1/concierge/proposals/{kind}/confirm`, `POST /v1/concierge/tools/{confirm,discard}` | three different shapes existed for one "pending confirmation" concept; one namespace, one shape. NOT a stored collection — confirm tokens deliberately live in the MCP adapter (ADR-0170), so `{kind}` is a namespace segment, not an `{id}` | 4 |
| `POST /v1/roles/assign`, `POST /v1/roles/revoke` | `POST /v1/partners/{username}/roles`, `DELETE /v1/partners/{username}/roles/{slug}` (+ new `GET`) | bare RPC verbs on a collection — the exact shape S4 bans, missed by the lint because `roles` (a noun) is the first segment | 4 |
| `/v1/partners/{username}/{consent,preferences}` (self-only; the username is theater) | `/v1/me/consent`, `/v1/me/preferences` | S5 — one idiom for caller-scoped data. `GET /v1/partners/{username}/profile` stays (reading *others* is legitimate); `deletion-requests` stays username-keyed (admin-on-behalf semantics may come with GDPR tooling) | 4 |
| `POST /v1/agents/{id}/bundle/add` + `DELETE /v1/agents/{id}/bundle/{other_id}` | `POST`/`DELETE` on the existing `/v1/agents/{id}/bundle/members[/{other_id}]` collection | verb leaf + asymmetric tree when the members collection already exists | 4 |
| `POST /v1/skills/{id}/list`, `POST /v1/skills/{id}/unlist` | `POST /v1/skills/{id}/listing`, `DELETE /v1/skills/{id}/listing` | "list" (publish to marketplace) actively collides with list-as-enumerate; the marketplace listing is a singleton sub-resource | 4 |
| `POST /v1/skills/{id}/evals/runs/{bronze,silver}` | `POST /v1/skills/{id}/evals/runs` with `{"tier": "bronze"\|"silver"}` | tier is an attribute of the run, not a sub-collection | 4 |
| `DELETE /v1/bindings/task/{id}` | `DELETE /v1/bindings/ticket/{id}` | the resource is called `tickets` everywhere else | 4 |

**Deliberately grandfathered (appraised and left, with reasons — do not "fix"
casually):**

- **`POST /v1/interactions` as the single engagement dispatcher** (questions,
  reviews, consultancy turns are all born through it, then live at their own
  collections). Looks wrong; is load-bearing — the engagement spectrum riding one
  submission endpoint is what keeps the outbox/metering/notifier spine uniform.
  Restructuring it is a re-architecture, not a rename.
- **Reversible toggle verb pairs** (`hide/unhide`, `publish/unpublish`,
  `retire/unretire`, `mute/unmute`). S4-legal, churn-to-benefit is poor.
  Rule for NEW endpoints: a reversible state gets a state leaf
  (`PUT …/visibility`), not a verb pair.
- **Per-setting endpoint sprawl** (`admin/collective/invite-ttl`,
  `…/live-updates`, `/v1/collectives/skills-native-allowed`). Owned by ADR-0175
  (collective settings store); renaming paths before that lands means churning
  them twice.
- **`GET /v1/errors/recent`** — arguably a filter-as-path (`/v1/errors?window=`
  would be truer), but it was just created by this ADR's own wave-2 table;
  re-renaming for purity benefits nobody.
- **The concierge BFF mirroring ~20 gateway paths verbatim.** Architecture
  choice, not naming. The real mitigation is a drift test diffing the proxy
  surface against the gateway surface.
- **OPEN QUESTION — the workspace tree.** The workspace slug is in practice the
  partner's username (web posts to `/v1/workspaces/{sess.Username}/…`), so
  `/v1/workspaces/{slug}/*` and `/v1/partners/{username}/*` are two parallel
  trees keyed by the same identity, and several children look mis-parented
  (`nominations` is a collective-level act; `network`/`cards` are partner-scoped
  facts; `marketplace/skills` is collective-level). Whether workspaces stay a
  first-class API concept is a domain-model decision, not a rename — needs its
  own design pass. Explicitly not resolved here.

## Enforcement

Two layers, matching what can and can't be checked mechanically:

1. **Lint (mechanical, CI-gated): `make api-lint`** (`tools/api-lint.sh`), wired
   into `.github/workflows/ci.yml` and the aggregate "All Clear" job. It greps
   every `mux.Handle[Func]("METHOD /v1/...")` (gateway/registry/meter/notifier/web)
   and `fastify.<verb>(...)("/v1/...")` (concierge) registration and checks two
   rules with zero false positives:
   - **S3** — any literal path segment containing `_`.
   - **S4** — a curated denylist of RPC-style root verbs (`interact`, `chat`,
     `broker`, `probe`, `discover`, `answer`, …) as the first path segment.

   S1/S2/S6 need human judgement (a kebab leaf like `collective-default` is legal,
   `llm-models` is not) — a heuristic here would either miss real offenders or
   false-positive on legitimate singleton leaves, so they are **not** auto-linted.
   Today's known offenders are grandfathered in the script so the gate is
   non-destructive: it only fails on **new or changed** registrations that repeat
   the mistake, not on the pre-existing surface wave-2 hasn't reached yet.

2. **Authoring checklist (human judgement, review-time):**
   `docs/architecture/api-design-checklist.md` — the working checklist for S1/S2/S5/S6
   and the three deciding questions above, walked whenever an endpoint is
   designed, added, renamed, or reviewed.

## Alternatives considered

- **Land this with the full rename in one PR.** Rejected: the combined change
  is large and conflict-prone. Decoupling "state + lint the rule" from "execute
  every rename" lets the standard exist and be enforced first.
- **Auto-lint S1/S2/S6 with a heuristic (e.g., "any hyphenated segment with 2+
  words is suspect").** Rejected — `collective-default`, `billing-policy`-style
  singleton leaves are legitimate compounds; a heuristic strict enough to catch
  `llm-models` would also flag legal leaves, adding review noise rather than
  removing it. Left to the checklist + reviewer judgement.
- **A deprecation-alias window for wave-2's renames.** Rejected — pre-1.0, only first-party callers exist; aliases would
  be dead weight someone has to remember to remove.
- **Version bump to `/v2`.** Rejected as disproportionate — `/v1` is young and
  these are corrections, not a contract overhaul.

## Consequences

- A single, statable, CI-enforced-where-mechanical rule exists; "follow
  ADR-0157 / run the checklist" replaces "copy the nearest endpoint" for every
  *new* endpoint from this point forward.
- The pre-existing offender surface is explicitly named and grandfathered, not
  silently ignored — the grandfather list in `tools/api-lint.sh` is itself the
  wave-2 todo list, and shrinks to empty as wave-2 lands.
- The nominations 5-shapes problem is named but deliberately not solved here —
  it needs its own design pass (wave-3), not a mechanical lint rule.
- A missed caller during wave-2's eventual renames will surface as a build or
  e2e failure, never a silent runtime 404 (no aliasing).

## References

- `tools/api-lint.sh` — the CI-gated lint implementing S3/S4
- `docs/architecture/api-design-checklist.md` — the authoring-time checklist for S1/S2/S5/S6
- ADR-0119 (multi-vendor/BYOK — origin of the `/v1/llm/*` family this ratifies as
  the model to follow)
- `docs/protocol/api.md` + `docs/protocol/openapi/` — the generated surface this
  convention governs
- #430 — the tracking issue for waves 1 (this ADR + lint), 2 (offender sweep), and
  3 (nominations consolidation)
