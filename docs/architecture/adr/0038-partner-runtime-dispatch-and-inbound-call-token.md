# ADR-0038: Partner-runtime dispatch + inbound dispatch over the call-token

**Status:** Accepted
**Implementation:** Implemented — gateway dispatch fork on `agents.runtime_url` (`services/gateway/runtime.go`), `services/mock-runtime`, inbound dispatch via call-token (`services/gateway/internal_dispatch.go`); the shared-secret fallback was removed by ADR-0071.
**Date:** 2026-05-25
**Supersedes:** —
**Superseded by:** ADR-0071 **in part** — the `INTERNAL_SERVICE_TOKEN` shared-secret fallback; the dispatch design stands.

## Context

ADR-0032 shipped the keystone: the gateway holds the collective signing key, is
the **sole minter** of call-tokens, and publishes its JWKS at
`/v1/.well-known/jwks.json`. `libs/auth` gained `Signer.Mint` / `VerifyCallToken`
/ `PublicJWKS`, and `services/gateway/runtime.go` gained
`partnerRuntimeClient.Invoke` (mint → POST `/v1/invoke` → status-map → enforce
mandatory safeguards). Those primitives are merged but have **no callers yet**.

Three threads were explicitly waiting on exactly this:

1. **ADR-0026** (Partner-hosted runtimes) was *design-only* — the dispatch path
   that mints a call-token and routes an interaction to a Partner's own runtime
   was deferred to Phase 3.
2. **ADR-0028** (inbound dispatch) recommended *Option B + a per-call signed
   call-token* but was deferred because "the collective signing key + JWKS do
   not yet exist."
3. **ADR-0031 item 3** (service identity for system/background calls) deferred
   for the same reason, calling out the `routeInbound` stub in the notifier as
   the thing waiting.

ADR-0032 removed the blocker for all three. This ADR records the two dispatch
decisions that consume it: **Partner-runtime dispatch** (registration + gateway
fork) and **inbound dispatch** (the notifier → gateway internal hop).

## Decision

### 1. Partner-runtime registration — `agents.runtime_url`

An agent gains an optional `runtime_url` (nullable `TEXT`, default empty):

- **Empty** → the existing local/concierge invocation path (canned or LLM). No
  behaviour change for any existing agent.
- **Set** → the gateway dispatches the interaction to the Partner-hosted runtime
  at that URL via `partnerRuntimeClient.Invoke`.

`runtime_url` plumbs through the registry the same way `system_prompt` /
`response_field` already do: the `agents` schema, the create path, and every
read that the gateway's `ResolveAccess` hot path depends on (`loadAgent` →
`GET /v1/agents/{id}/access`). It is owner-settable metadata, not an ACL.

### 2. Gateway dispatch fork

In `handleInteract`, the assistant/consultancy arm checks the resolved agent's
`RuntimeURL`. When set, the gateway builds an `invokeRequest` from the verified
caller + agent + payload and calls `partnerRuntimeClient.Invoke` instead of the
local `invokeAgent`. The returned `invokeResponse.Usage`
(model / tokens / cost / duration) is recorded into the interaction payload the
**same way the local LLM path records `model` + `tokens`** — so the meter and
billing projections need no special case. The contract's returned status maps
into the interaction record via the mapping already in `runtime.go`.

Safeguards stay a **Gateway Behaviour** (FR35/36/37): the runtime path attaches
the gateway's own authoritative safeguards envelope for assistant level exactly
as the local path does — a Partner runtime cannot disable platform safety. The
contract *also* mandates the runtime self-attest safeguards in its response;
`Invoke` enforces presence (a 2xx with no safeguards is downgraded to `error`),
and those self-attested safeguards are surfaced in the interaction payload
(`runtime_safeguards`) for transparency/audit. So there are two distinct things:
the gateway-authored envelope (authoritative, always present) and the runtime's
self-attestation (a compliance gate, surfaced).

### 3. Inbound dispatch — service secret authenticates the *service*, call-token asserts the *partner*

The notifier completes the hop it stubs today (`routeInbound`) by calling a new
gateway endpoint **`POST /v1/internal/dispatch`**. Two distinct concerns, two
distinct mechanisms — this is the crux of reconciling ADR-0028's "signed
call-token" recommendation with ADR-0032's "gateway is the sole minter":

- **Authenticating the caller is a trusted platform service** — a shared service
  secret (`INTERNAL_SERVICE_TOKEN`) in `Authorization: Bearer`, constant-time
  compared. Backstopped by ADR-0031 invariant 4 (internal services are never
  publicly routable). This answers *"are you allowed to ask me to dispatch?"*
- **Asserting on whose behalf the action is taken** — the **gateway mints a
  call-token** (it is the sole minter) carrying the verified inbound sender as
  `caller_partner_id`. This is ADR-0028's literal requirement: *"a signed
  assertion that service S is acting on behalf of partner P."* The token is the
  auditable identity assertion attached to the resulting write.

The notifier never mints — it only verifies senders against the channels table
(the authoritative enrollment check) and hands the verified sender to the
gateway. The gateway, holding the only signing key, produces the assertion. The
write itself reuses the gateway's existing review-reply / question-answer logic,
so there is no second copy of that logic (the coupling ADR-0028 Option A warned
about is avoided).

Why a service secret and not a call-token for the notifier→gateway hop: the
notifier *cannot* mint (ADR-0032), and giving it a signer would spread the
signing surface — exactly what ADR-0032 rejected ("one signing surface"). The
secret authenticates the *service*; the *identity* assertion is still the
gateway-minted, signed call-token. Neither concern is served by a shortcut.

## Consequences

- **ADR-0026 promoted** from design-only to implemented: there is now a real
  dispatch path to a Partner-hosted runtime, exercised end-to-end by
  `services/mock-runtime` + tutorial E2E 27.
- **ADR-0028 resolved** (Option B, with the per-call signed call-token its
  recommendation asked for) and **ADR-0031 item 3 closed** — the `routeInbound`
  stub and its `rejection_reason = "routing stubbed (ADR-0028)"` give way to a
  real dispatch. The historical stubbed `inbound_messages` rows stay as record.
- **`/v1/internal/dispatch` is a new non-public endpoint.** It must never be
  publicly routable (invariant 4) and requires `INTERNAL_SERVICE_TOKEN` to be
  configured; absent the secret the gateway refuses the route and the notifier
  soft-skips (no silent mis-dispatch).
- **One mechanism, two consumers.** The same `Signer` mints for both
  Partner-runtime invocation and inbound dispatch; verifiers (a Partner runtime;
  the gateway's own internal hop) check against the one published JWKS.
- A leaked call-token is usable for ≤5m against ≤1 audience; a leaked service
  secret lets a network-adjacent attacker *request* a dispatch but still cannot
  forge a partner identity (the gateway only attributes to senders the notifier
  verified). The secret is a coarse gate, not the identity boundary.

## Alternatives considered

- **Give the notifier its own signer** (true per-service signed token). Rejected
  — spreads the private-key blast radius across services, the explicit anti-goal
  of ADR-0032 ("one signing surface").
- **Notifier writes the gateway's tables directly** (ADR-0028 Option A).
  Rejected — duplicates the review/question write logic and drifts from the
  gateway's safeguards/audit. ADR-0028 already argued this down.
- **`runtime_url` as an ACL subject/level rather than agent metadata.** Rejected
  — it describes *where the agent runs*, not *who may reach it*; ACLs stay about
  access. The two compose: ACL decides admission, `runtime_url` decides venue.

## References

- [ADR-0026 — Call-token, not JWT forwarding, for Partner-hosted runtimes](./0026-call-token-not-jwt-forwarding-for-partner-hosted-runtimes.md) — promoted to implemented by this ADR
- [ADR-0028 — Service-to-service trust for inbound channel routing](./0028-service-to-service-trust-for-inbound-channels.md) — resolved by this ADR (Option B + signed call-token)
- [ADR-0031 — Service trust boundary & auth model](./0031-service-trust-boundary-and-auth-model.md) — item 3 closed by this ADR
- [ADR-0032 — Collective signing key + call-token minting](./0032-collective-signing-key-and-call-token-minting.md) — the keystone this consumes
- PRD FR62 (external compute), NFR9 (mutual trust), NFR24 (hot-swap providers), FR35/36/37 (safeguards)
