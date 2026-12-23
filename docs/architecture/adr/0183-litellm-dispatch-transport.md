# ADR-0183: LiteLLM as an optional dispatch transport behind the `LLMProvider` seam

**Status:** Proposed
**Implementation:** Not started — design-only
**Date:** 2026-07-21
**Builds on:** ADR-0119 (the `LLMProvider` contract and two-axis resolution this slots behind), ADR-0117/0118 (true-cost ledger + distribution — explicitly *unaffected*, and the reason the proxy's own billing plane is rejected), ADR-0129 (outbox/projection integrity — extended with a reconciliation signal), ADR-0149/0150/0151 (model catalogue discipline new vendors ride in on)
**Relates:** ADR-0159 (smart model routing — deliberately *not* delegated to the proxy; see §Rejected), the deferred concierge token-streaming item (ADR-0141 follow-on)

---

## Context

The dispatch layer today is two hand-built vendor adapters (`services/gateway/llm.go` Anthropic, `services/gateway/openai.go` OpenAI) behind the 3-method `LLMProvider` interface (`Complete`, `Validate`, `Vendor`), mirrored once more in TypeScript for the concierge (`services/concierge/src/provider.ts`). ADR-0119 names Bedrock and Gemini as intended next adapters; neither exists. There is no token streaming anywhere, retry/backoff is thin, and every new vendor costs a bespoke adapter **twice** (Go + TS), each with its own token-bucket mapping quirks (OpenAI's cached-token subtraction being the canonical example).

[LiteLLM](https://github.com/BerriAI/litellm) is an open-source AI gateway fronting 100+ providers behind one OpenAI-compatible wire protocol, with mature retry/failover, streaming, and a spend-tracking/virtual-key control plane. An evaluation (2026-07-21) found the overlap with our stack is real but **asymmetric**: LiteLLM is better at *moving requests* (vendor breadth, streaming, resilience); Collective is better at *accounting for them* (per-key-source markup buckets, per-relationship distribution, effective-dated price book, fail-honest key resolution, outbox integrity). Adopting LiteLLM's control plane would be a downgrade dressed as a simplification; adopting its transport is almost pure gain.

The `LLMProvider` interface was designed as exactly this seam. This ADR decides to use it that way.

## Decision

**LiteLLM is adopted as an optional, operator-configured dispatch transport. The Collective gateway remains the sole control plane and the sole billing plane. LiteLLM never holds vendor credentials, never routes across models, and never bills.**

### 1. Deployment shape: a dumb pipe, not a control plane

The LiteLLM proxy runs as one additional container in the stack (dev `docker-compose.yml`; prod box topology per ADR-0163), **config-file only, with no database**. We do not use virtual keys, teams, budgets, or the admin UI — the gateway is the proxy's only client, authenticated by a single master key from the environment. This keeps the ops bill to one stateless container and keeps every piece of LiteLLM's control plane (the part that would compete with ours) switched off.

The image is **pinned by digest**, bumped deliberately (LiteLLM's release cadence is fast and historically uneven; an unpinned tag is an uncontrolled dependency inside the billing-adjacent path).

### 2. A `liteLLMProvider` behind the existing seam

A single new adapter implements `LLMProvider`, speaking OpenAI-compatible `/chat/completions` to the proxy and addressing models as `<vendor>/<model>` (LiteLLM's convention). Which vendors dispatch via the proxy is **static operator configuration** (`LLM_TRANSPORT_<VENDOR>=direct|litellm`, default `direct`): `LLMClient.providers` registers either the native adapter or the proxy adapter per vendor at startup. This is a deployment choice, not a runtime fallback — there is no dynamic direct-vs-proxy switching per call, so a request's transport is always knowable from config.

`resolveModelVendor`/`resolveLLM` (`services/gateway/llm_resolve.go`) are untouched: which model runs and whose key pays are resolved exactly as today; only the wire hop after resolution changes.

`Validate` (the no-spend BYOK save-time probe) goes through the same transport as `Complete` for that vendor — a key that will be *used* via the proxy must be *validated* via the proxy, or the probe stops proving what it claims to prove.

### 3. Key custody stays in the gateway — per-request pass-through, non-negotiable

The gateway continues to decrypt the resolved key (partner BYOK / collective / platform, via `workspacekey.go` + `llmKeyAtScope`) per call and forwards it **per-request** to the proxy, which passes it through to the vendor (LiteLLM's client-side credential path). LiteLLM's own credential store stays empty.

This is the load-bearing constraint of the whole ADR. The ADR-0118 markup buckets and the ADR-0119 "whose key pays" axis both assume the *actual vendor credential* the caller configured is the one presented to the vendor. Moving custody into the proxy (vendor keys in LiteLLM's DB, gateway sending a proxy virtual key) would relocate the trust boundary, obsolete the workspace-key encryption story, and make `key_source` a claim rather than a fact. Rejected below, permanently — a future ADR that wants proxy-side custody must supersede this one explicitly, not drift into it.

### 4. Fail-honest survives: the proxy must not be clever

LiteLLM's config disables everything that could violate ADR-0119 §6: **no fallback model lists, no cross-model routing, no cross-provider retries, no caching that answers without the vendor**. Same-model transport-level retries (connection resets, 5xx) are acceptable — they change no billing or attribution semantics. A broken BYOK key must still surface as the caller's readable auth error, never as a silent descent to another key or model. `ProviderError` classification is preserved by mapping LiteLLM's error passthrough (it forwards vendor status codes and bodies) into the existing structured shape; a config-review checklist item in the rollout slice asserts the proxy config contains no `fallbacks`, `router_settings` model groups, or caching blocks.

### 5. Usage and pricing: vendor-native facts, proxy-normalized convenience rejected

The adapter populates the four `LLMTokenUsage` buckets and echoes the **vendor's own model string** into the ledger path, taken from LiteLLM's passthrough of the native response (not from LiteLLM's normalized/aliased view), so the ADR-0117 base-alias-prefix price-book matching keeps matching what it matches today. If the proxy's echo for some vendor proves lossy for a bucket (e.g. cache-write granularity), that vendor stays on `direct` transport until resolved — token-bucket fidelity outranks transport convenience, because a wrong bucket is a wrong ledger row.

### 6. The proxy's cost opinion becomes a reconciliation signal, never a billing input

LiteLLM computes its own per-call cost (`x-litellm-response-cost`). The adapter captures it into the `llm.usage` event as an **advisory field** (`transport_cost_opinion`, nullable). The logger stores it alongside `computed_cost`; it participates in *nothing* downstream — not cost rollups, not distribution, not partner-facing usage. Its one job: an integrity check in the ADR-0129 family that flags rows where the two opinions diverge beyond a tolerance, catching stale price-book rows and bucket-mapping bugs for free. Two systems pricing the same call independently is only a liability if you let both of them bill; as a cross-check it is the cheapest audit we will ever get.

### 7. The payoff: new vendors become configuration

With the proxy transport live, Bedrock / Gemini / Vertex (the ADR-0119 backlog) each become: a catalogue row + price-book row (ADR-0149/0150 discipline, `collective-llm-models` skill), an `isLLMVendor` constant + BYOK `adapter_type`, and a LiteLLM config entry — **no new Go or TS adapter**. Token streaming similarly becomes a gateway-side decision (the proxy already streams) rather than a per-vendor implementation project; streaming itself remains out of scope here.

### 8. Concierge follows, later

`services/concierge/src/provider.ts` keeps its direct adapters in the first slices; a later slice points it at the proxy with the same per-request pass-through rules, collapsing the two-runtimes-one-contract maintenance burden. Until then the concierge simply doesn't get proxy-only vendors — acceptable, since agent dispatch is where vendor breadth is actually demanded.

## Slices

- **S1 — Proxy + adapter, parity only:** compose service (pinned digest, no DB), `liteLLMProvider`, transport flags default `direct`; prove Anthropic + OpenAI byte-equivalent behaviour (usage buckets, error classification, BYOK pass-through, `Validate`) via the existing e2e surface with `litellm` transport enabled in dev.
- **S2 — Reconciliation:** `transport_cost_opinion` through outbox → logger → integrity count + tolerance alert.
- **S3 — First proxy-only vendor:** Bedrock or Gemini end-to-end (catalogue, BYOK adapter_type, config entry), proving §7's claim.
- **S4 — Concierge transport parity.**
- **S5 (unscheduled) — Streaming spike** riding the proxy; owned by the concierge-streaming follow-on, not this ADR.

## Rejected alternatives

- **LiteLLM as billing/control plane** (virtual keys, its spend logs as truth): duplicates the ledger, has no concept of key-source markup buckets, per-relationship distribution, or attribution-to-agent-owner, and would demote ADR-0117/0118 to a mirror of a community project's schema. Our billing model is the product; the proxy's is a generic SaaS shape.
- **Proxy-side key custody** (§3): a trust-boundary move that breaks the meaning of `key_source` and the BYOK encryption story. Also concentrates every tenant's vendor credentials in the one component we update most often.
- **Delegating model routing to LiteLLM**: ADR-0159 exists precisely because silent difficulty-based routing spends a Partner's staked reputation without consent. The proxy transports; it never chooses.
- **Just writing the Bedrock/Gemini adapters by hand**: viable, and remains the fallback if S1 finds the proxy's passthrough fidelity wanting — but it pays the two-runtime adapter tax forever and buys no streaming/resilience. The container-ops cost of §1 was judged smaller than that recurring tax.
- **LiteLLM Enterprise**: nothing gated there (orgs hierarchy, SSO/SCIM, audit UI) is used — the gateway is the only client.

## Consequences

One more container (Python) in dev and prod topologies; a pinned-digest bump cadence to own; the §4 config-review checklist as a standing guard. In exchange: the ADR-0119 vendor backlog collapses to configuration, resilience and streaming stop being bespoke work, and the billing pipeline gains an independent per-call cross-check while remaining, unchanged, the single source of truth.
