# ADR-0048: Invitations & collective-issued member identities

**Status:** Accepted
**Implementation:** Implemented — this PR (Capability #8). `invitations` table +
`libs/auth` member-session-token primitive; the gateway `POST /v1/invitations/accept`
(anonymous, registry-gated) mints the token; **the registry + gateway both verify
member tokens against the collective JWKS** (the registry primes the gateway's
well-known JWKS at boot, fail-closed with a startup-race retry — the ADR-0032
"services verify against the collective JWKS" consequence, now realized); web
`/join` magic-link turns the token into a session.
**Date:** 2026-05-26
**Supersedes:** —
**Superseded by:** —

## Context

ADR-0047 makes every contractor/associate a `partners` row. But partner rows are
**seed-only** today: there is no runtime create-partner endpoint, and Keycloak
ships `registrationAllowed:false` — the `partner_id` claim maps to `partners.id`
by hardcoded UUID equality on seeded users. Choosing the single-actor model
therefore **forces a runtime identity-provisioning path** that does not exist.

Two things are needed: (1) a Partner-generated, scoped **invitation** (FR72 —
"scoped access parameters and onboarding context"), and (2) a way for the invitee
to **authenticate** after accepting, given the seed-only reality.

We already built the relevant keystone. ADR-0032 gives the collective a signing
key (held by the gateway), a published JWKS at `/v1/.well-known/jwks.json`, and
`libs/auth` verification of a **second issuer** (`iss`=collective) cleanly
separated from Keycloak partner JWTs. But those are **≤5m, per-call** call-tokens
(`sub`=request_id) for service hops — not standing login credentials.

## Decision

1. **The invitation is a DB-backed, single-use, expiring record** (`invitations`),
   not a signed JWT. The raw token is sent to the invitee; only its **sha256
   hash** is stored. It carries `tier`, optional `engagement_id` (required for
   `associate`, NULL for `contractor`), `invitee_username`, and an
   `onboarding_context` JSONB (FR72). State is explicit
   (`pending|accepted|revoked|expired`) so a Partner can revoke a pending invite
   and acceptance is idempotent — state a signed JWT cannot carry. Gated by
   `network:invite` (owner-only, ADR-0047).

2. **Identity is collective-issued, not Keycloak-provisioned.** Accepting an
   invitation, in one transaction:
   - creates the `partners` row (`invitee_username` / display name),
   - applies the tier scope (Contractor → `network_membership` edge; Associate →
     edge + `engagement.associate` role at the engagement + the engagement's
     `agent_acls`/`engagement_shares`),
   - and mints a **member session token** — a *third* token class (below).

3. **Member session token = third token class on the collective key.** Distinct
   from Keycloak partner JWTs and from call-tokens:

   | | issuer | `sub` | TTL | use |
   |---|---|---|---|---|
   | Keycloak partner JWT | Keycloak | partner_id | session | full Partners |
   | call-token (ADR-0032) | collective | request_id | ≤5m | one service/outbound hop |
   | **member session token** | collective | **partner_id** | **hours (configurable)** | invited member's standing credential |

   It is a new `libs/auth` primitive (`MintMemberToken` / `VerifyMemberToken`,
   `token_use:"member_session"` claim) signed with the **same** key and verified
   against the **same** JWKS the services already trust — so the only new wiring
   is teaching each service's auth middleware to accept a `member_session` token
   as a partner identity (mapping `sub`→partner_id, `collective_id` claim), never
   confusing it with a call-token (different `token_use`, different TTL bound).

4. **Two login paths, by design.** Full Partners authenticate via Keycloak OIDC
   (ADR-0024). Invited members authenticate via a **magic-link** carried by the
   invitation → the web service establishes the same kind of server-side session,
   backed by a member session token rather than a Keycloak code exchange.

## Consequences

- **Self-contained + testable.** The accept flow needs no Keycloak Admin API
  write; E2E can invite → accept → use scoped access entirely within the platform
  we control. Avoids standing up runtime Keycloak user provisioning.
- **The collective owns the member lifecycle end-to-end** — mint, scope, meter
  (ADR-0049), and revoke all live in-platform. FR77 revoke is a platform action,
  not a Keycloak user-disable; a revoked member's standing token is rejected once
  its short-ish TTL lapses (and its scope is already gone).
- **A standing collective-issued credential is a larger surface than a ≤5m
  call-token** — mitigated by a bounded TTL (re-minted on the magic-link path),
  the `token_use` separation, and the same single-minter custody as ADR-0032
  (gateway holds the private key).
- **Two login paths** is real added surface in the web service — accepted as the
  cost of not coupling transient external collaborators to the org IdP.

## Alternatives considered

- **Provision a Keycloak user at runtime (one identity model).** Rejected — new
  Admin-API write dependency on the accept path, flips the invite-only
  registration policy, ties contractor lifecycle to Keycloak user lifecycle, and
  makes E2E depend on Keycloak being writable. Heavier for what may be short,
  scoped engagements.
- **Invitation as a long-TTL signed JWT (reuse `Signer.Mint`).** Rejected — it
  can't be revoked before expiry or marked single-use without server state, so
  we'd need the `invitations` table anyway; and it strains the call-token TTL
  cap. The DB record is the source of truth; the token is just a lookup secret.
- **Defer identity issuance (membership/scope only, accept out-of-band).**
  Rejected — an invitation you can't accept-and-log-in-with is not a complete
  vertical slice (the project's quality bar), and would ship a shortcut.

## References

- ADR-0024 (OIDC redirect + PKCE for web), ADR-0026 (call-token format), ADR-0032
  (collective signing key + minting + JWKS), ADR-0031 (service trust boundary),
  ADR-0047 (membership tiers — what acceptance scopes), ADR-0049 (cost attribution)
- PRD FR58 (reduced onboarding scoped to engagement), FR72 (scoped invitations +
  onboarding context)
- `libs/auth/calltoken.go` (the `Signer` this extends), `libs/auth/membertoken.go` (new)
