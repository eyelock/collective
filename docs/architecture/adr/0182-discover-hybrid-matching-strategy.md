# ADR-0182: Discover matching — weighted lexical ranking + embedding search, hybrid, with an unmet-demand floor

**Status:** Proposed — **deferred** (see §Deferral: the design is settled, the build is explicitly not scheduled; triggers below)
**Implementation:** Not started. Do not start without a trigger condition (§Deferral) being met.
**Date:** 2026-07-18
**Builds on:** ADR-0117/0119 (true-cost ledger, BYOK key-resolution ladder — embedding calls ride the same ladder), ADR-0149/0150 (LLM model catalog / platform-default discipline — where the embedding model entry lands), ADR-0012 (outbox — how demand signals reach the notifier/gap-report pipeline)
**Relates:** #390 (this issue), T21.11/T21.12 and T23.5-7 (e2e unmet-demand regression guardrails this design must keep green)

---

## Context

`discover` (the concierge's agent-search surface, `services/registry/agent_search.go` → `handleListAgents`) started as a single `ILIKE '%query%'` substring match: multi-word natural-language queries like "uplifting music" matched nothing even when a relevant agent existed, because no agent's name/description literally contains that phrase.

PR #535 (2026-07-14) fixed the concrete examples in #390 by tokenising the query and requiring every token (after a small stopword strip) to independently `ILIKE`-hit `name` or `description` on the same row — AND-across-tokens, not OR. This was a deliberate middle ground: OR-across-tokens (tried earlier, dropped) matches on any single incidental word and floods results, which **suppresses the unmet-demand signal** (T21/T23 — deliberately-unserved queries like "subsea welding certification advice" must come back empty so the gap-report pipeline fires). AND-across-tokens keeps that floor intact and passes today's fixtures. This ADR supersedes that code as the *terminal* answer to #390, but keeps it as the qualification gate (§Part 1) — the tokeniser, stopword list, and AND gate survive unchanged; only ordering and the semantic layer are added around them.

AND-across-tokens is still, by the issue's own analysis, the "insufficient middle case": it has no notion of *relevance*, only presence/absence, and it returns nothing for any query where a genuinely-needed word never appears anywhere in the target agent's text — "help me relax with music" misses an agent described only as "uplifting music for focus", even though a human would call that a match. Two directions were named as the real fix: weighted/ranked scoring, or semantic/embedding search. The decision below designs both as one hybrid, then **defers the expensive half until a trigger condition makes it worth paying for** (§Deferral).

## Decision

Four parts. Part 1 and Part 4 are cheap and independently shippable. Parts 2–3 are the expensive infrastructure half, deferred.

### Part 1 — Weighted ranking on top of the existing AND gate (qualification unchanged)

**Qualification does not change.** A row qualifies on the lexical layer exactly as PR #535 left it: every non-stopword token hits `name ILIKE '%tok%' OR description ILIKE '%tok%'` on the same row. This gate is the proven unmet-demand floor — T21/T23 stay green by construction, because no row that fails today's gate qualifies tomorrow.

One additive qualification path: **whole-phrase name match** — if the entire trimmed query is a substring of `a.name` (`a.name ILIKE '%<whole query>%'`), the row qualifies regardless of tokens. This restores the pre-#535 full-string behaviour as a shortcut (a query that *is* an agent's name always finds it, even if a stopword strip would mangle it) and cannot admit noise: the full multi-word phrase appearing inside a name is as precise as lexical matching gets.

> **Rejected variant, recorded because it looks attractive:** a pure score-threshold gate (`score >= min(NAME_WEIGHT, DESC_WEIGHT × token_count)`) where any single name-token hit qualifies a query of any length. That formula has a hole that regresses the exact thing the gate protects: name matching is substring `ILIKE`, so a five-token unserved query sharing one incidental word with any agent's *name* (names here are things like `say-it-better`, `tell-me-a-joke` — common words) would flip an unmet-demand fixture from empty to served. Qualification stays boolean; weights are for ordering only.

**Ranking is the new part.** Among qualifying rows, compute `lexical_score` = Σ per token: `NAME_WEIGHT` (10) if the token hits `name`, else `DESC_WEIGHT` (1) if it hits `description` (a token hitting both counts once, as a name hit). Whole-phrase name matches additionally get `PHRASE_BONUS` (100) so an exact-name hit always outranks incidental token overlap. `handleListAgents`/`countAgents` gain `ORDER BY lexical_score DESC, a.name` when `q != ""` (today's `ORDER BY a.name` stays for the unfiltered list).

This alone does not fix "relax" vs "uplifting" — no lexical scheme can; the words share no substring. That is what Part 2 is for.

### Part 2 — Embedding infrastructure (deferred; new capability, not currently present anywhere in the repo)

Confirmed during scoping: no `pgvector` extension, no embeddings-capable model in the `llm_models` catalog, no `/v1/embeddings`-shaped dispatch path anywhere in `services/gateway`. This is new infrastructure, not a config flip.

- **Extension + schema:** switch the Postgres image (`docker-compose.yml`, `infra/prod/postgres/Dockerfile`) to a `pgvector`-enabled build (`pgvector/pgvector:pg16`, or `apt-get install postgresql-16-pgvector` on the existing image — the infra slice picks whichever keeps the Dockerfile smallest), `CREATE EXTENSION IF NOT EXISTS vector`, add `agents.search_embedding vector(1536)` (nullable — an agent without an embedding simply doesn't participate in the semantic layer). An `hnsw`/`ivfflat` index is deferred until row volume warrants it; correctness doesn't depend on the index.
- **Dimension coupling, accepted:** `vector(1536)` hardcodes the embedding model's output width into the schema. Swapping models later means a column migration plus a full re-embed. This is accepted deliberately, and the supersession contract is pre-written: **the backfill script (below) is the model-swap tool** — it re-embeds every agent whose embedding is null, so a swap is "migrate column width, null the column, run backfill", nothing bespoke.
- **Embedding model:** seed one embeddings-capable model into `llm_models`/`llm_price_book` (OpenAI `text-embedding-3-small` — cheap, already-integrated vendor, 1536 dims). This is a new *kind* of catalog entry (no chat/completion shape) — the catalog needs a capability discriminator value for "embeddings", not just "chat".
- **Dispatch + key resolution:** an embeddings call path in `services/gateway` alongside the existing chat dispatch — a narrow `Embed(ctx, text) ([]float32, error)` on the same vendor-client shape. It rides the **ADR-0119 key-resolution ladder unchanged** (partner key → collective key → platform key, per that ADR's precedence) and is metered through the ADR-0117/0118 true-cost ledger like any other vendor call. A collective whose resolved ladder produces no embeddings-capable key gets **lexical-only discover** — fail-open to the cheaper layer, never a failed request.
- **Re-embed on write:** the registry's agent write handlers (`workspace_agents.go`: `handleCreateAgentInWorkspace`, `handleUpdateAgentRuntime`, `handleUpdateAgent`) trigger an embed of `name + " " + description` after a successful write. Fire-and-forget with a logged failure — an agent write must never fail because the embedding call failed; the agent stays lexical-only until retried. **Direction of the call matters:** the registry does *not* grow a dependency on the gateway (today's dependency arrow is gateway→registry and stays that way). The re-embed is requested via the outbox (ADR-0012): the write emits an `agent.embed_requested` event; a gateway-side consumer performs the embed and writes `search_embedding` back. This also gives retry-on-failure for free, via whatever redelivery the consumer already has.
- **Backfill / self-heal:** one idempotent sweep — find agents with a non-null `name`/`description` and a null `search_embedding`, embed them. Run once as backfill at rollout; **scheduled periodically thereafter as the self-heal for write-path embed failures** (same query, so staleness from fire-and-forget failures is bounded by the sweep interval, not unbounded). The sweep is part of this ADR's definition of done, not a fast-follow — a log-and-continue write path without a sweep is a silent-staleness generator.

### Part 3 — Hybrid combination (deferred with Part 2), with the unmet-demand floor preserved

A row qualifies for discover if **either** the lexical gate passes (Part 1) **or** the semantic layer qualifies: cosine similarity between the query's embedding and `search_embedding` exceeds `SEMANTIC_MIN` (calibrated empirically against the T21/T23 fixture set — deliberately-unserved queries must stay below threshold against every seeded agent).

This is an OR of two independently-precise signals, not the OR-across-tokens flooding rejected earlier: that rejection was OR-ing *individual word presence*, which admits noise on any incidental word; this ORs two axes that each carry their own precision floor (lexical: full-AND or whole-phrase-name; semantic: a calibrated similarity threshold, not "any nonzero similarity").

**Query-time embedding — the operationally hard half, designed here explicitly:**

- **Who embeds the query:** the **gateway**, not the registry. The gateway already sits in front of the discover flow and owns LLM dispatch; it embeds the query and passes the vector to the registry as an opaque search parameter. The registry never calls a vendor and never calls the gateway — the dependency arrow is unchanged.
- **Degradation:** the embed call gets a short timeout (~1s budget inside the discover request). On timeout, vendor error, or no resolvable embeddings key, discover proceeds **lexical-only, silently** — a vendor outage degrades match quality, never availability. The response is identical in shape either way.
- **Cost + attribution:** the query embed is metered to the **querying partner's collective** through the standard ladder — same attribution shape as any other call that partner triggers. It is fractions of a cent, but it is not free, and BYOK collectives see it on their ledger like everything else.
- **Caching:** an in-process LRU of `(normalized query → vector)` with a short TTL. Discover queries repeat heavily (the concierge retries, users rephrase minor variants); a small cache removes most of the latency and nearly all of the marginal cost. Cache hits are not re-metered.

**Ranking across the two layers — banded, not blended.** Lexical and semantic scores are not commensurable (one is an unbounded weighted token sum, the other is cosine in [0,1]); no normalisation formula makes comparing them honest. So: **rows qualifying on the lexical gate rank first** (ordered by `lexical_score` per Part 1), **semantic-only qualifiers rank below them** (ordered by similarity). A literal word match the user typed is always at least as credible as a vector neighbour, so the band order is defensible and the implementation is trivial.

**Tripwire:** `SEMANTIC_MIN` is a number picked against today's fixture set, not a physical constant — it can drift as the agent catalog grows near-duplicate descriptions. The discover-quality eval (Part 4) is the tripwire: if it goes red on a currently-passing unmet-demand case, `SEMANTIC_MIN` is the first suspect, and the fixture is never adjusted to route around it.

### Part 4 — Discover-quality eval (buildable now, independent of Parts 2–3)

A new eval suite (fits the `internal/evals` shape from ADR-0178 if that extraction has merged by build time, else a standalone `tests/e2e` chapter) asserting, across a table of `(query, expected_agent_or_none)` cases drawn from real discover queries plus the T21/T23 unmet-demand set:

- Genuinely-served queries (including verbose/paraphrased ones the AND gate alone would miss, e.g. "help me relax with music" against an "uplifting music" agent — semantic-layer cases, active only once Parts 2–3 land) return the expected agent, ranked first.
- Genuinely-unserved queries (the full T21.11/T21.12, T23.5-7 fixture set, verbatim) return empty.
- **No live vendor calls in CI, and no mocks either — pinned real embeddings.** A mocked embedding cannot detect semantic-threshold drift (the tripwire fires on real vector geometry, which a mock doesn't have). Instead: compute vectors for the fixture queries and fixture agents **once against the real model**, commit them as fixture data, and run threshold assertions against those. CI stays vendor-free while the `SEMANTIC_MIN` assertions stay real. Re-pinning the fixtures is only needed on a model swap — the same event that re-runs the backfill.
- One **freshness assertion**: update a fixture agent's description, run the embed consumer, assert `search_embedding` changed. This turns the re-embed-on-write path into a red test instead of a trusted log line (active once Part 2 lands; the eval ships with the case marked pending until then).

The lexical-only subset of this eval (AND-gate cases + unmet-demand cases + Part 1 ranking-order cases) is buildable **today** with zero new infrastructure, and is the durable guardrail that makes any future Part 2–3 build safe to attempt.

## Deferral

Parts 2–3 are **explicitly not scheduled**. The cost side is the largest item in the design: a Postgres base-image change across dev/CI/prod, a new metered dispatch path, an outbox consumer, backfill + self-heal sweep, and two threshold calibrations. The benefit is unproven at small catalogue sizes; and a discover *miss* is not purely a bug here — misses feed the unmet-demand pipeline, a signal the platform actively wants.

**Triggers — revisit (don't auto-build; re-open #390 or a successor) when any of these becomes true:**

1. A real user-reported discover miss that weighted lexical cannot fix (no token overlap between a reasonable query and the right agent's text).
2. A collective's agent catalog exceeds ~200 agents — the point where browsing stops substituting for search and ranking quality starts to matter.
3. The demand pipeline starts logging repeated near-miss queries (same intent, paraphrased, repeatedly unserved) — evidence the vocabulary-gap class is occurring in the wild rather than in fixtures.

Parts 1 and 4 (weighted ranking + the lexical eval) are small, infra-free, and may be scheduled independently whenever they earn a slot — they are worthwhile hygiene but not urgent; nothing above blocks on them.

## Consequences

- **When built,** every agent write and every discover query gains one metered embedding call (cached/coalesced as designed above) — cheap, non-zero, attributed through the standard ladder; and Postgres requires the `vector` extension in every environment — a base-image change, not optional; `docker-compose.yml` and `infra/prod/postgres/Dockerfile` move together, and a stale image fails loudly at migration time (`CREATE EXTENSION` errors), not silently at query time.
- **Until built,** discover remains AND-across-tokens (+ Part 1 ranking, if/when landed): precise, unmet-demand-safe, and known-blind to vocabulary gaps. That blindness is a recorded, accepted limitation with named triggers — not an open question.
- The eval (Part 4) is the standing regression guard for any future change to matching, thresholds, or fixtures — landing it early is what makes the deferred build safe to pick up cold later.

## Alternatives considered

- **Weighted lexical only (no embeddings, ever).** Rejected as the terminal answer: the vocabulary-gap class ("relax" vs "uplifting") is structurally unfixable in lexical space, and the issue's own analysis names it as the real problem. Deferral-with-triggers keeps the design ready without paying for it early.
- **Embeddings only (drop the lexical layer).** Rejected: pure semantic search has no floor as legible as AND-across-tokens' absence-of-any-token-overlap. Calibrating `SEMANTIC_MIN` alone to hold T23's adjacent-vocabulary cases ("email me at leak@example.com about deep sea mining" must not match a mining-adjacent agent on similarity to "deep sea") is materially harder than holding it with two independent signals where the lexical gate already carries the proven cases.
- **Score-threshold lexical gate (single formula for qualification and ranking).** Rejected — see the recorded variant in Part 1; the single-name-token qualification hole regresses T21/T23.
- **Blended cross-layer scoring (normalise lexical and cosine into one number).** Rejected for banded ranking: the two scales aren't commensurable, any normalisation constant is arbitrary, and banded order (literal matches first) is both simpler and easier to defend to a user asking "why did this rank above that".
- **External vector DB (Pinecone/Weaviate) instead of pgvector.** Rejected: agents already live in Postgres, row counts are small, and a second datastore for one column is exactly the dependency ADR-0175's "don't build a primitive for one consumer" discipline argues against.
- **Registry calls gateway synchronously for embeddings.** Rejected: it inverts the service dependency arrow (gateway→registry today) and puts a vendor call inside the registry's request path. The outbox consumer (writes) + gateway-side query embedding (reads) keep the arrow intact.
