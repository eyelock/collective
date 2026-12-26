# ADR-0119 — LLM provider adapter, multi-vendor selection, and partner BYOK

**Status:** Accepted
**Implementation:** Done (branch `feat/llm-provider-adapter-byok`) — gateway provider-adapter with **Anthropic + OpenAI** Go adapters (Chat Completions, `max_completion_tokens`, cached-input bucketing) + two-axis resolver + BYOK, concierge vendor-neutral loop (Anthropic + OpenAI adapters), web pickers + catalogue/default + BYOK key management with **validate-on-save** (gateway-side no-spend auth probe) + Test-key. Catalogue + price-book seeded for both vendors (OpenAI gpt-5 line). e2e ch57 + feature-reference twin cover both vendors.
**Date:** 2026-06-20
**Builds on:** ADR-0117 (the `llm_usage` ledger + `vendor`/`model` it already records), ADR-0086/0097 (the unified, encrypted `integrations` credential substrate BYOK reuses), ADR-0094 §6 / ADR-0049 (the caller-pays lineage), ADR-0061 (concierge — the second call site), ADR-0025 (build on YNH; NFR24 hot-swap intent)
**Supersedes:** — (the gateway's Anthropic-only `llm.go` becomes the first adapter, not a replaced decision)

> **Amended for [#39](https://github.com/eyelock/collective/issues/39) — an operator's own model server, and models with no price.** See the Amendment at the end.

---

## Context

The platform is hardcoded to Anthropic in two places: the gateway's agent-invoke
(`services/gateway/llm.go`, raw Messages API — *"only this file knows the
Anthropic wire shape"*) and the concierge orchestration loop
(`services/concierge/src/chat.ts`, `@anthropic-ai/sdk`). There is no abstraction —
no interface, no provider switch. `agents.preferred_model` exists (FR66, migration
`20260529000000`) as a bare string but is **never consumed at runtime**.

The PRD already names the target: a *provider-agnostic* core with *hot-swappable
model providers* (NFR24) and per-agent model selection (FR66). And the hard part
of BYOK — encrypted, scoped credential storage — **already exists**: the unified
`integrations` table (ADR-0086/0097) holds per-partner and per-collective creds
today for channel adapters. So this is mostly *wire up the substrate we have*, not
*invent one*.

This ADR delivers: a provider adapter so any vendor can be plugged; vendors set at
the **collective** level *and* brought by a **partner** (BYOK); a vendor/model
chosen as a **default per agent** (including collective-owned agents). It
**explicitly excludes** dynamic/cheapest-at-runtime routing — ADR-0117's ledger +
price book make that *possible* later, but the model here is a deterministic pin.

## Decision

### 1. One provider-adapter interface; Anthropic is the first implementation

A narrow, vendor-agnostic LLM contract, implemented per runtime (Go in the
gateway, TypeScript in the concierge):

- **in:** system prompt, messages, resolved `model`, optional tool definitions,
  `max_tokens`, and the resolved credential.
- **out:** content + any tool calls, and **`usage`** = the four token buckets +
  `vendor` + `model` — feeding the ADR-0117 ledger directly.

The gateway's `llm.go` becomes the `anthropic` adapter behind this interface;
`openai`, `bedrock`, `gemini`, … implement the same contract. Shared concerns
(NFR26 retry/backoff/timeout) live in the dispatch wrapper, not per adapter.

### 2. A `(vendor, model)` catalogue, gated by `enabled` + capabilities

A new `llm_models` catalogue (`vendor`, `model`, `display_name`, `enabled`,
`supports_tools`, `context_window`, …) is the set of selectable models. Pricing
stays in ADR-0117's price book (identity/capability vs effective-dated rates are
different concerns). A model is selectable for an agent or a collective only if it
is `enabled` **and** has a price-book row — otherwise its cost can't be metered.
Seeded with the Anthropic models in use; admins enable more as adapters land.

### 3. Two independent resolution axes — which model, and whose key

Both are deterministic precedence chains resolved at dispatch (no optimiser):

**Which `(vendor, model)`?** — a hard pin, most-specific wins:
`agents.preferred_vendor` + `preferred_model` (FR66; collective-owned agents too)
→ `collective_llm_defaults` → platform default (env, today `claude-haiku-4-5`).

**Whose key pays the resolved vendor?** — caller-pays lineage:
the **caller's** partner BYOK key for that vendor (`integrations`,
`owner_scope='partner'`) → the **collective** key for that vendor
(`owner_scope='collective'`) → the platform env key. The level chosen is recorded
as **`key_source`** (`partner` \| `collective` \| `platform`) on the ledger row —
the exact signal ADR-0118 §4 waits on.

The axes are orthogonal **on purpose**: *what runs* is the agent owner's call (a
behaviour/quality property of the agent); *who pays* follows the caller (the
platform's established cost spine, ADR-0094 §6 / 0049). Owner picks
`openai:gpt-x`, caller brought their own OpenAI key → the caller's key pays, the
owner's chosen model runs.

### 4. BYOK = a new family of integration adapter types (reuse, don't reinvent)

Vendor credentials are `integrations` rows (ADR-0086/0097): new `adapter_type`s
`anthropic`/`openai`/`bedrock`/`gemini`/…, `owner_scope` `partner` (BYOK,
workspace-key encrypted) or `collective` (collective-key encrypted). That is the
"multiple vendors at the collective level **and** partners bring their own"
requirement, met by the substrate that already exists. The one difference from
channel adapters: LLM integrations are **credential-only** — no forum binding, no
inbound webhook — consumed at dispatch by the key-resolver (§3), not the binding
fanout. `integration:manage` gates collective-scope keys (the ADR-0091 pattern); a
partner manages their own.

### 5. Schema deltas

- `agents`: add **`preferred_vendor`** beside the existing `preferred_model` (both
  nullable; `NULL` = inherit). Typed, not a composite string — queryable and
  validated against the catalogue. Applies to `owner_scope='collective'` agents.
- new **`collective_llm_defaults`** (`collective_id` PK, `default_vendor`,
  `default_model`) — one row per collective (the `cost_distribution_policy`
  precedent).
- new **`llm_models`** catalogue (§2).
- `llm_usage` (ADR-0117) gains **`key_source`** (§3); `vendor`/`model` already there.
- BYOK keys: **no new table** — `integrations` (§4).

### 6. Broken-key behaviour: fail honest, never silent platform fallback

The key precedence (§3) means "use the most specific key that **exists**." A key
that exists but is missing/invalid **fails the call honestly** with a clear error
to whoever configured it — it does **not** silently descend to the platform key.
Silent fallback would bill the platform for a partner's broken config and hide the
misconfiguration. NFR26 retry/backoff still covers *transient* vendor errors.

### 7. Out of scope (named, not forgotten)

- **Dynamic/cheapest routing.** The model is a pin (agent → collective →
  platform), not a ceiling an optimiser may beat. The ADR-0117 ledger + price book
  make cost-based routing possible later; choosing vendor/model at runtime by
  price/quality is its own future ADR.
- **Per-key negotiated rates.** Until a BYOK config can carry its own rates,
  ADR-0118 §4's price-book estimate is the floor.

## Alternatives considered

- **Composite `vendor:model` string in `preferred_model`** rather than a typed
  column. Rejected — unparsed strings are a recurring foot-gun; `preferred_vendor`
  is queryable and validates against the catalogue.
- **Key follows the agent owner, not the caller.** Considered (an owner may want
  their own key for their agent), but rejected as the default — it breaks
  caller-pays (ADR-0094 §6) and lets owner semantics spend on a caller's behalf. A
  future "owner-subsidised agent" mode can opt in under its own ADR.
- **Silent platform fallback on BYOK failure.** Rejected (§6) — hides misconfig
  and produces surprise platform spend.
- **A bespoke `llm_credentials` table.** Rejected — duplicates the encrypted,
  scoped `integrations` substrate (ADR-0086) for no gain; reuse is the house rule.
- **Abstract only the gateway, leave concierge on the SDK.** Rejected — the
  concierge is the heaviest spender and a real vendor surface; both runtimes
  implement the contract or "multi-vendor" is a half-truth.

## Consequences

- **Adding a vendor = one adapter impl + catalogue rows + price-book rows**, no
  core change — NFR24 satisfied for real, not aspirationally.
- **BYOK rides existing encrypted creds.** The only new wiring is the
  resolve-by-vendor-at-dispatch consumption pattern; storage, encryption, scope,
  and the management UI substrate already exist (ADR-0086/0097).
- **`key_source` unblocks ADR-0118 §4** — the BYOK exclusion + partner-prepaid
  estimate become real once this lands.
- **Concierge gets resolvable too.** Its hardcoded `claude-sonnet-4-6` becomes the
  collective default → platform default (per-agent doesn't map to discovery).
- **Web surfaces:** collective-admin enables models + sets the collective default +
  manages collective vendor keys (the integrations tab gains the LLM family);
  partners add their own vendor keys (BYOK) on the same tab; agent-edit picks
  vendor+model by `display_name` typeahead — never a raw model string.
- **The provider-adapter + resolver stores are pure pgx/seam** — E2E-owned
  diff-cover exclusion (ADR-0030/0036); the resolution precedence and key-source
  logic are unit-tested at the seam with fakes.

## Amendment — an operator's own model server, and models with no price ([#39](https://github.com/eyelock/collective/issues/39))

**The operator's server stands in for the `openai` vendor.** When the gateway has
`OPENAI_API_BASE` (the API base, such as `http://localhost:11434/v1`, read as the
concierge reads it), every `openai` call the gateway makes, chat and embeddings,
goes there. It is an operator setting; nothing a member enters changes it.

It is not a vendor of its own beside `openai`. One setting then moves both the
gateway and the concierge, and no new vendor runs through pins, defaults, key
kinds and pickers. The cost: one installation cannot use both OpenAI's service
and its own server, and the seeded `gpt-*` catalogue rows are sent to the
operator's server too, so retire those it does not serve.

**Keys (§3 does not apply to this vendor while the setting is on).** The server
gets `OPENAI_API_KEY`, or no `Authorization` header when that is empty. A key a
member or a collective saved for OpenAI is never sent to it, not even to be
checked. Usage is stamped `key_source = platform`. `OPENAI_API_KEY` is read by
the gateway only together with the address.

**A model with no price can be selected (replaces the price-book condition in
§2).** `POST /v1/llm/models` with no rates adds the catalogue row with no
price-book row; a rate of 0 is still a price, and means free. Its usage is
recorded with its tokens and `priced_at` NULL, and reads **no price set** where
a cost would otherwise read zero. Because such calls cost nothing to the ledger,
no spend cap limits them, and skill routing (ADR-0159) never picks an unpriced
model.

## References

- PRD **FR66** (per-agent model selection), **NFR24** (hot-swappable providers), **NFR26** (provider rate-limit handling)
- [ADR-0117 — true cost metering: the `llm_usage` ledger](./0117-true-cost-metering-llm-usage-ledger.md) — records `vendor`/`model`; gains `key_source` here
- [ADR-0118 — true-cost distribution](./0118-true-cost-distribution-supersedes-interaction-proxy.md) — consumes `key_source` for BYOK exclusion (§4)
- [ADR-0086 — unified integration instances](./0086-unified-integration-instances.md) and [ADR-0097 — unified integrations API](./0097-unified-integrations-api-edit-in-place.md) — the encrypted credential substrate BYOK reuses
- [ADR-0094 §6 — cost follows the caller](./0094-collective-owned-agents.md) and [ADR-0049](./0049-associate-cost-attribution-to-the-introducing-partner.md) — the caller-pays key axis
- [ADR-0061 — concierge orchestration layer](./0061-concierge-orchestration-layer.md) — the second adapter site
- [ADR-0091 — collective instances bind admin-only](./0091-collective-instances-bind-admin-only.md) — the `integration:manage` gate reused for collective keys
