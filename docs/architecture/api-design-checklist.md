# API path-design checklist

Authoritative source: [ADR-0157](architecture/adr/0157-http-api-path-conventions.md).
This is its working checklist — walk it whenever you design, add, rename, or
review an HTTP endpoint on any service (gateway, registry, meter, concierge).

The dominant (good) convention already in the codebase is **resource-nested
plural nouns** — `/v1/agents/{id}/acls`, `/v1/workspaces/{slug}/agents`,
`/v1/billing/policy`, `/v1/usage/cost`. New endpoints match it. Past sprawl came
from authors copying the nearest example instead of a rule; these are the rules.

## The six rules

| # | Rule | One-line test |
|---|---|---|
| **S1** | Plural resource collections, nested: `/v1/{collection}[/{id}[/{sub}…]]`. | Is the path a noun hierarchy, not a verb? |
| **S2** | Group siblings under a shared parent; `parent/child`, never `parent-child`. | Did you hyphen-mash two nouns? Split them with `/`. |
| **S3** | kebab-case for multi-word segments; **snake_case is banned**. | Any `_` in a path? Fix it. `make api-lint` catches this one. |
| **S4** | State changes are POSTs on the resource (`/{coll}` to create, `/{coll}/{id}/{verb}` to act). No bare top-level verbs. | Is the first segment a verb (`interact`, `answer`, `chat`)? Re-root it on a resource. `make api-lint` catches this one too. |
| **S5** | Reserved prefixes keep meaning: `internal/` (svc-to-svc), `admin/` (admin-gated), `me/` (caller-scoped), `.well-known/`. | Does the prefix's access model match what it implies? |
| **S6** | Collections plural, singletons & mass nouns singular. | Does it take an `{id}`? Plural. One-per-scope? Singular. |

`make api-lint` (CI-gated, `tools/api-lint.sh`) mechanically enforces S3 and S4
against every registered route, with today's pre-existing offenders grandfathered
pending the wave-2 rename sweep (#430). S1/S2/S5/S6 need judgement a script can't
safely automate — that's what the rest of this checklist is for.

## Decide the shape in three questions

1. **Collection, leaf, or namespace?**
   - **Collection** — many instances, takes `{id}`, **plural**: `agents`,
     `models`, `nominations`. → `/v1/models` + `/v1/models/{id}`.
   - **Singleton leaf** — one per scope, no `{id}`; a kebab compound is fine
     here (it names one concept, not two mashed collections): `billing/policy`,
     `llm/collective-default`, `llm/config`.
   - **Namespace prefix** — groups related things, not itself addressable (you
     don't `GET /v1/llm` any more than `GET /v1/billing`): `llm/`, `admin/`,
     `billing/`.

   The deciding test: **would this segment ever take an `{id}` or a
   sub-collection?** Yes → its own plural collection segment. No → a singular
   kebab leaf.

2. **Singular or plural?** Collection → plural. Singleton / mass noun /
   namespace → singular. (`agents`, `models` vs `inbox`, `me`, `usage`, `llm`,
   `collective-default`.)

3. **Nest it, or keep it top-level?** Nest under a parent **only when the child
   belongs to an existing instance of that parent.** A draft does not belong to
   an agent (the agent doesn't exist yet — the draft *becomes* it), so
   `agent-drafts` is a sibling of `agents`, **not** `/v1/agents/{id}/drafts`.

## Known anti-patterns (do / don't)

| Don't | Do | Why |
|---|---|---|
| `/v1/llm-models` | `/v1/llm/models` | S2 — `llm` is a namespace, `models` a collection |
| `/v1/llm-vendors` | `/v1/llm/vendors` *(only if vendors become a managed resource)* | S2; don't model a resource you don't have — a model carries its vendor as an attribute |
| `/v1/collective-llm-default` | `/v1/llm/collective-default` | S2 + explicit-over-magic (name the scope) |
| `/v1/agent_drafts/{id}` | `/v1/agent-drafts/{id}` | S3 (snake); sibling of agents, not nested under one |
| `/v1/agents/{id}/drafts` | `/v1/agent-drafts/{id}` | nest-only-when-owned: no agent exists during drafting |
| `POST /v1/interact` | `POST /v1/interactions` | S4 — creating an interaction |
| `POST /v1/answer` | `POST /v1/questions/{id}/answers` | S4 — an answer belongs to a question |
| `POST /v1/chat` (concierge) | `POST /v1/concierge/chat` | S4 — root the verb on the service resource |
| `GET /v1/discover` (concierge) | `GET /v1/concierge/discover` | S1 — a verb, not a noun; group the BFF reads under the service |
| `/v1/consultancy/{id}` | `/v1/consultancies/{id}` | S6 — it's a collection, must be plural |
| `POST /v1/consultancy-intent` | `POST /v1/consultancies` | S2 + S4 — creating a consultancy, not a bare compound verb |
| `/v1/notifications/mark_all_seen` | `PUT /v1/notifications/seen` | S3 + S4 |
| `/v1/my-profile` (concierge) | `/v1/me/profile` | S5 — `my-*` is a fourth word-separator idiom for the same caller-scoped concept `/v1/me/*` already names |
| `/v1/agent/nominations` | `/v1/ownership-transfers` (+ `/v1/agents/{id}/ownership-transfers`) | S6 — singular `agent`; own collection, distinct from the unrelated membership-nomination concept sharing the old name |
| `POST /v1/{feature}/propose` + `/confirm` as its own root namespace | `POST /v1/concierge/proposals/{kind}` + `…/confirm` | one confirm-flow shape, one namespace — don't mint a new root verb-phrase per confirmable feature |
| `POST /v1/roles/assign` | `POST /v1/partners/{username}/roles` | S4 in disguise — a noun first segment doesn't make `assign`/`revoke` resource-oriented |
| `POST /v1/things/{id}/enable` + `/disable` (any reversible toggle pair) | `PUT /v1/things/{id}/enablement` (a state leaf) | verb pairs multiply; a state has one address. Existing pairs (`hide/unhide`, `publish/unpublish`, `mute/unmute`, `retire/unretire`) are grandfathered — don't copy them |
| `POST /v1/skills/{id}/list` | `POST /v1/skills/{id}/listing` | "list" collides with list-as-enumerate; name the resource, not the action |
| `POST /v1/{collection}/runs/{variant}` | `POST /v1/{collection}/runs` with `{"variant": …}` body field | a variant is an attribute of the created resource, not a sub-collection |

The offenders above are today's known surface, tracked for the wave-2/3/4 rename
sweeps (#430) and grandfathered in `tools/api-lint.sh` in the meantime — don't
copy them into new endpoints.

## Before you add or change an endpoint

1. Run the three questions above; write the path.
2. Grep the existing surface for the resource — reuse the established collection
   segment, don't invent a parallel one (that is how `nominations` ended up
   reachable multiple different ways):
   `grep -rohE '"(GET|POST|PUT|PATCH|DELETE) /v1[^"]*"' services/*/`.
3. Add the swagger annotations (`// @Router /v1/…`, `@Summary`, `@Param`,
   `@Success`) on the handler — the OpenAPI spec is generated from them
   (`make generate-api-spec`).
4. Run `make api-lint` locally before you push — it's the same gate CI runs.
5. If you renamed a path, update **every** first-party caller in the same
   change: web handlers, the CLI (`clients/cli`), concierge proxies, and the
   e2e chapters (`tests/e2e/`). Pre-1.0 we break-and-fix, never alias
   (ADR-0157). A missed caller must surface as a build or e2e failure, never a
   runtime 404.
