<!-- audience: contributor -->
# Tutorial 57: Multi-Vendor LLM Selection & Partner BYOK (ADR-0119)

The platform is no longer hardcoded to one LLM vendor. Any vendor can be plugged
in behind a provider adapter; a `(vendor, model)` is chosen as a per-agent pin or
a per-collective default; and a Partner (or collective) can **bring their own
key** so their calls are billed to them, not the platform.

The automated twin is [`tests/e2e/57-multi-vendor-byok.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/57-multi-vendor-byok.sh).

## Why

Before [ADR-0119](../architecture/adr/0119-provider-adapter-multi-vendor-byok.md),
the gateway's agent-invoke and the concierge's orchestration loop both spoke
Anthropic's wire shape directly — no interface, no provider switch — and
`agents.preferred_model` (FR66) was stored but never consumed at runtime. There
was also no way for a Partner to pay for their own usage with their own key.

This is mostly *wiring up substrate we already have*: the encrypted
`integrations` table (ADR-0086/0097) that holds per-partner and per-collective
channel credentials now holds LLM keys too, as a new `adapter_type` family.

## How it works

Two **orthogonal** resolution axes, resolved at dispatch (no optimiser — the
model is a deterministic pin, not a ceiling):

1. **Which `(vendor, model)` runs** — the agent owner's call, most-specific
   wins: `agents.preferred_vendor` + `preferred_model` → `collective_llm_defaults`
   → platform env default. Surfaced for selection by `GET /v1/llm/models` (the
   enabled `llm_models` catalogue) and persisted typed, never as a raw string.

2. **Whose key pays the resolved vendor** — the caller's, caller-pays lineage
   (ADR-0094 §6 / 0049): the caller's partner BYOK key for that vendor →
   the collective key → the platform env key. The tier chosen is recorded as
   **`key_source`** (`platform` | `collective` | `partner`) on the `llm_usage`
   ledger row — the exact signal [ADR-0118](../architecture/adr/0118-true-cost-distribution-supersedes-interaction-proxy.md) §4 waits on.

BYOK keys are `integrations` rows with `adapter_type` of `anthropic` / `openai` /
… and `owner_scope` `partner` or `collective` — credential-only (no forum
binding, no inbound webhook), consumed at dispatch by the key resolver.
`integration:manage` gates collective-scope keys and the collective default.

Both LLM execution sites are vendor-neutral behind the same adapter contract:
the **gateway** agent-invoke path (`invokeAgent`) dispatches a resolved
`(vendor, model, key)` through gateway-side Go adapters (Anthropic + OpenAI), so
a partner-pinned GPT agent runs end-to-end on a direct invoke — not only inside
the concierge. The OpenAI adapter speaks Chat Completions with
`max_completion_tokens` (the GPT-5 line rejects the legacy `max_tokens`) and maps
usage onto the four ledger buckets, subtracting cached prompt tokens from the
input bucket so a cache hit prices at the read rate alone (no double count).

**Fail honest (§6):** a configured key that is missing or invalid fails the call
honestly to whoever set it — it never silently descends to the platform key, and
never returns the canned reply for an LLM agent. The platform tier keeps the
long-standing canned dev fallback (no surprise spend).

**Validate on save:** a BYOK key is checked the moment it's saved — the gateway
runs a cheap, no-spend auth probe (a models-list `GET`) against the vendor,
**gateway-side where the key is decrypted**, and the Models tab reports *verified*
vs *rejected* inline. A stored key can be re-checked anytime with **Test key**.
The key never transits HTTP to the concierge.

**Your own model server:** an operator who sets `OPENAI_API_BASE` on the gateway
(an API base such as `http://localhost:11434/v1`) has every `openai` call go to
that OpenAI-compatible server, with `OPENAI_API_KEY` or, when that is empty, no
key. Saved OpenAI keys are not used or sent there. Add the server's models to the
catalogue with their own rates, or with none: their usage then reads **no price
set**, not zero
([ADR-0119 amendment](../architecture/adr/0119-provider-adapter-multi-vendor-byok.md)).

The concierge resolves its `(vendor, model)` per-collective from a keyless
`GET /v1/llm/config` and dispatches through its own TypeScript provider adapters
(Anthropic + OpenAI) using its per-vendor platform env keys — a decrypted key
never transits to it (concierge spend is collective-borne, ADR-0117 §5).

## Walkthrough

Kai is a collective admin (seed); Sam is a plain partner. `$GATEWAY_URL` is
`http://localhost:7100`, `$REGISTRY_URL` is `http://localhost:7101`.

### 1 — The selectable catalogue

```bash
curl -s -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/llm/models"
```

**T57.1** — the response `models` includes the seeded, enabled Anthropic rows
`anthropic/claude-haiku-4-5`, `anthropic/claude-sonnet-4-6`, and
`anthropic/claude-opus-4-8`.
**T57.1b** — and it is genuinely multi-vendor: the OpenAI frontier line
`openai/gpt-5.4-nano`, `openai/gpt-5.4-mini`, `openai/gpt-5.4`, and
`openai/gpt-5.5` is seeded alongside, each with its own price-book row.

### 2 — A per-agent vendor/model pin (create path)

```bash
curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"e2e-c57-pinned","classification":"assistant","preferred_vendor":"anthropic","preferred_model":"claude-opus-4-8"}' \
  "$REGISTRY_URL/v1/workspaces/sam/agents"
```

**T57.2** — the agent is created with a non-empty `agent_id`.
**T57.2b** — the workspace listing reports the pin back as
`preferred_vendor=anthropic`, `preferred_model=claude-opus-4-8`.

### 3 — Re-pin via the edit-existing PATCH

```bash
curl -s -X PATCH -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d '{"preferred_vendor":"anthropic","preferred_model":"claude-sonnet-4-6"}' \
  "$REGISTRY_URL/v1/agents/$AGENT_ID?collective_id=c0"
```

**T57.3** — the listing now reports `anthropic/claude-sonnet-4-6` (the
edit-existing path the create-only builder previously lacked).

### 4 — The collective default → resolved by `/v1/llm/config`

```bash
curl -s -X PUT -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"vendor":"anthropic","model":"claude-sonnet-4-6"}' \
  "$GATEWAY_URL/v1/llm/collective-default"

curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/llm/config"
```

**T57.4** — the PUT returns `status: ok`.
**T57.4b** — `GET /v1/llm/config` resolves to
`vendor=anthropic`, `model=claude-sonnet-4-6`, `key_source=platform`.
**T57.4c** — the default can equally be an OpenAI model: setting
`{"vendor":"openai","model":"gpt-5.5"}` resolves `/v1/llm/config` to
`openai/gpt-5.5` — genuine cross-vendor selection, not an Anthropic-only knob.

### 5 — Only enabled-catalogue models are selectable

```bash
curl -s -o /dev/null -w '%{http_code}' -X PUT -H "Authorization: Bearer $KAI_TOKEN" \
  -H 'Content-Type: application/json' -d '{"vendor":"openai","model":"gpt-nonexistent"}' \
  "$GATEWAY_URL/v1/llm/collective-default"
```

**T57.5** — a model not in the enabled catalogue is refused with `400` (its cost
couldn't be metered — pick-from-enabled).

### 6 — Setting the default needs `integration:manage`

**T57.6** — the same PUT as Sam (a plain partner) returns `403`.

### 7 — `key_source` rides the ledger

```bash
curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d '{"vendor":"anthropic","model":"claude-sonnet-4-6","input_tokens":100,"output_tokens":50,"key_source":"partner"}' \
  "$GATEWAY_URL/v1/llm/usage"
```

**T57.7** — once the logger drains the outbox, the `llm_usage` row for that
`usage_id` carries `key_source = 'partner'` (the ADR-0118 §4 BYOK signal). A
report with no `key_source` defaults to `'platform'` at insert.
**T57.7b** — an OpenAI usage row prices for real: 1,000,000 input tokens at
`gpt-5.5` ($5.00/Mtok) lands `computed_cost = 5.000000`, proving the seeded
OpenAI price-book rows meter true cost (a missing rate would have priced it 0).

### 8 — A partner stores a BYOK key

```bash
curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d '{"owner_scope":"partner","adapter_type":"anthropic","display_name":"e2e-c57-byok","credentials":{"api_key":"sk-ant-..."}}' \
  "$GATEWAY_URL/v1/integrations"
```

**T57.8** — the integration is created with a non-empty `id`.
**T57.8b** — it lists as the caller's `adapter_type=anthropic`,
`owner_scope=partner` instance; the `api_key` (a write-only secret) is never
returned in the projection.
**T57.8c/d** — the same partner adds an `openai` key too, and it lists as a
second `adapter_type=openai`, `owner_scope=partner` instance — the *who-pays*
axis carrying two vendors side by side. (Saving through the web Models tab also
runs validate-on-save against the vendor; the API leg here exercises persistence
only, since the probe needs a real vendor call.)

### 9 — A Partner's own default model (the partner tier)

```bash
curl -s -X PUT -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d '{"vendor":"anthropic","model":"claude-opus-4-8"}' \
  "$GATEWAY_URL/v1/llm/partner-default"
```

**T57.9** — the PUT returns `status: ok` (the partner tier sits between the
agent pin and the collective default in the *what-runs* chain).
**T57.9b** — `GET /v1/llm/partner-default` reflects `anthropic/claude-opus-4-8`.
**T57.9c** — an unlisted model is refused `400`; clearing with `{"vendor":"","model":""}`
returns the partner to *inherit the collective default*.

### 10 — Clearing the collective default falls back to the platform default

```bash
curl -s -X PUT -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"vendor":"","model":""}' "$GATEWAY_URL/v1/llm/collective-default"
```

**T57.10** — with the collective default cleared, `GET /v1/llm/config` resolves
back to the platform tier (`vendor=anthropic`, the platform default model).

## In the UI

New agent wizard, step 3 Behaviour, with system prompt and response field.

![New agent wizard, step 3 Behaviour, with system prompt and response field](images/multi-vendor-byok-wiz3.png)

Workspace settings, Models tab with the rate card.

![Workspace settings, Models tab with the rate card](images/multi-vendor-byok-settings-models.png)

Collective admin model catalogue with rates and retire controls.

![Collective admin model catalogue with rates and retire controls](images/multi-vendor-byok-admin-models.png)

- **Agent builder, step 3** and **agent detail → Setup → Model**: a vendor/model
  picker chosen by display name (the option value carries `vendor|model`).
- **Admin console → Models tab**: set the collective default from the enabled
  catalogue (Anthropic or OpenAI).
- **Workspace settings → Models tab**: a Partner's own default model, the rate
  card for both vendors, and **bring-your-own-key** management — add an
  `anthropic` or `openai` key (write-only `API key` field), which is
  **validated on save** (verified / rejected reported inline) and can be
  re-checked with **Test key**. A cross-axis hint warns when the chosen default
  runs on a vendor the Partner holds no key for (runs fall to the collective key
  or fail honest).
