# ADR-0028: Service-to-service trust for inbound channel routing

**Status:** Accepted
**Implementation:** Implemented — Option B: per-request call-token (`services/notifier/inbound.go::routeInbound` → `services/gateway/internal_dispatch.go::handleInternalDispatch`); `INTERNAL_SERVICE_TOKEN` fallback removed by ADR-0071
**Date:** 2026-05-23
**Supersedes:** —
**Superseded by:** —

## Context

Wave 3 C9 introduced inbound channels — a Partner can reply to a Collective email (or, later, a Slack thread) and have the reply land in the source review thread / question. The notifier polls Mailhog (dev) for new replies, verifies the sender, looks up the subject_id, and is ready to dispatch a review-reply or question-answer.

The question this ADR addresses: **how does the notifier dispatch the action?** It doesn't hold a Keycloak JWT for the sender — the sender is a partner, not a service identity.

Three viable patterns:

### Option A — Notifier writes directly to the DB

The notifier replicates the gateway's review-reply / question-answer writes itself:

- INSERT `review_turns` + UPDATE `review_threads.last_activity_at` + INSERT `outbox_events`
- Or INSERT `outbox_events` with `engagement_level=question status=answered`

Pros: simple. No new auth surface. Everything stays inside one process.

Cons:
- **Couples notifier to the gateway's write shape.** Any change to the review-turn or question-answer flow has to be made in two places.
- Risks divergence — gateway may evolve safeguards, validation, audit hooks that notifier doesn't follow.

### Option B — Add an internal trust endpoint on the gateway

New endpoint `POST /v1/internal/dispatch` that accepts a shared secret in `Authorization: Bearer <SERVICE_TOKEN>` and a `caller_partner` in the body. The gateway impersonates that partner for the call.

Pros:
- **Single source of truth** for review-reply / question-answer logic — gateway owns the write, notifier just calls.
- Service token is a single secret managed by env; rotation is operational.
- Generalises beyond inbound channels (any future "I am a service acting on behalf of X" use case reuses this).

Cons:
- New auth surface — anything with the service token can act as anyone. Needs scoped tokens or per-call signing in a stricter posture.
- Adds an endpoint that's deliberately not in the public API. Risk of accidentally exposing it (mitigation: bind to localhost in dev, IP-allow-list in prod).

### Option C — Mint a real Keycloak JWT for the sender

The notifier uses a Keycloak service account with `impersonate` permission to obtain a token for the sender, then calls the existing `/v1/interact` endpoint with that token.

Pros:
- Reuses the existing auth posture exactly — gateway sees a real partner JWT.
- No new endpoints; no new internal trust model.

Cons:
- **Adds a dependency** on Keycloak's token-exchange / impersonation feature, which needs explicit configuration on every collective realm.
- Token exchange has its own ops surface (which clients can impersonate whom, audit trail).
- Heavier per-call cost — a Keycloak round-trip for every inbound message.

## Decision

**Option B implemented.** The notifier mints a per-request call-token (using `libs/auth.Signer`, the same collective signing infrastructure as ADR-0026/0032) asserting the verified inbound sender's partner ID. The gateway verifies the token signature against its own JWKS before dispatching. The `INTERNAL_SERVICE_TOKEN` fallback has been removed; `COLLECTIVE_SIGNING_KEY_PEM` is now required in all environments (ADR-0071).

Reasoning for Option B over A:
- A's coupling is real and would bite repeatedly. Every change to gateway's review/question logic needs to remember the notifier mirror.
- B's "new endpoint" concern is a one-time architectural cost; the upside (one source of truth for the writes) compounds.

Reasoning for Option B over C:
- C adds a Keycloak-feature dependency that's heavier than the problem warrants.
- We don't actually need a partner-shaped JWT; we need a signed assertion that "service S is acting on behalf of partner P".

## Consequences

- Notifier calls `POST /v1/internal/dispatch` with a signed token (re-using the JWKS infrastructure from ADR-0026's call-token pattern)
- Same endpoint becomes the path for any future "service acts on behalf of partner" use case (scheduled batch operations, system-driven reminders)

## Alternatives considered

See above — Options A and C.

## References

- [ADR-0026 — Call-token, not JWT forwarding, for Partner-hosted runtimes](./0026-call-token-not-jwt-forwarding-for-partner-hosted-runtimes.md) — the call-token mechanism Option B reuses
- PRD FR9 (authentication), FR10 (authorisation), FR12 (auditability)
