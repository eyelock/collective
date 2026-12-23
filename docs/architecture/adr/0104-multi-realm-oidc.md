# ADR-0104: Multi-Realm OIDC — One Shared Stack Verifies Many Realms

**Status:** Accepted
**Implementation:** Implemented — `libs/auth` `NewMulti` (issuer→JWKS map, three-step `VerifyToken`: insecure parse → issuer allowlist → per-issuer verify) consumed via `OIDC_ISSUER_URLS` by gateway/registry/meter, the web collective resolver, and concierge's mirrored `JWKS_BY_ISSUER` verifier; both cross-realm forgery tests are merge gates and green (#207); startup JWKS prime-with-backoff added for first-boot ACME timing (#211); the `collective-mcp` HTTP adapter's `validateBearer` brought onto the same multi-issuer allowlist (its own `parseIssuerURLs`/`makeValidateBearer` mirroring concierge, with an unknown-issuer-rejected-before-crypto test) (#239).
**Date:** 2026-06-11
**Implements:** ADR-0103 (installation model)

## Context

ADR-0103 establishes that one installation hosts N collectives, each with its own Keycloak
realm (`c0`, `c1`, …). The current identity layer has a single hard blocker: `libs/auth/auth.go`
`New(ctx, issuer, audience)` accepts ONE issuer, builds ONE JWKS cache, and asserts one
issuer URL exactly. This is shared by gateway, registry, web, meter, and concierge — so
none of them can currently serve more than one realm.

The signing/member/call-token plane (ADR-0071, `COLLECTIVE_SIGNING_KEY_PEM`) is already
collective-agnostic: member tokens and call tokens carry `collective_id`/`collective_slug`
as per-mint claims, and the notifier resolves collective from the database (not from the
token issuer). One shared signing key works for all collectives — no per-collective signing
key plumbing is needed.

## Decision

Extend `libs/auth` to accept a *set* of trusted Keycloak realm issuers. The `iss` allowlist
is the new trust gate; collective identity continues to come from the `collective_id` JWT
claim (set as a Keycloak user attribute per realm).

### Core change (`libs/auth/auth.go`)

Replace the scalar `issuer`/`jwksURL` fields with an `issuers map[string]string` (issuer
URL → JWKS URL). Keep the single `jwk.Cache` (it namespaces by URL internally).

Add `NewMulti(ctx, []string issuers, audience string)` that primes one JWKS cache entry per
trusted issuer (fails closed at startup if any issuer's cert endpoint is unreachable). Keep
`New(ctx, issuer, audience)` as a single-issuer shim delegating to `NewMulti` — all dev
paths and existing callers stay unchanged.

New `VerifyToken` protocol:

1. Parse the raw token WITHOUT a keyset (read-only, to extract `iss`). Malformed token →
   reject.
2. Look up `jwksURL` from the `issuers` map by `iss`. **Unknown issuer → reject before any
   cryptographic operation.** (The unverified parse is safe here because we are only reading
   a string before the real trust decision in step 3.)
3. Verify the token against that issuer's keyset only, re-asserting `jwt.WithIssuer(iss)` in
   the `jwt.Parse` call. `VerifyClaims` (lines 98–146) is unchanged.

### Security invariant

A token minted by realm c0 MUST NEVER validate as collective c1. This is enforced by:
(a) the allowlist rejects unknown issuers before crypto; (b) the JWKS keyed to the token's
asserted `iss` is used for signature verification; (c) `jwt.WithIssuer(iss)` re-asserts the
issuer during signature verification — so a token whose `iss` was tampered to point at c0
but signed by c1's key fails against c0's keyset.

### Env shape

Services read `OIDC_ISSUER_URLS` (comma-separated full issuer URLs). If empty, fall back to
the single `OIDC_ISSUER_URL` — dev environments with a single realm require no change.

### Member/call-token plane stays single-issuer

There is one shared gateway, so one `COLLECTIVE_ISSUER` and one shared JWKS. Member and
call tokens carry `collective_id`/`collective_slug` as claims; the per-collective trust
boundary is the claim plus collective-scoped SQL — not the issuer. `EnableMemberTokens` is
unchanged.

### Web host→realm routing

The web service (`services/web`) must also become realm-aware: a `resolveCollective`
middleware maps `r.Host` (e.g. `c1.collectives.eyelock.net`) to a per-collective OIDC
config (issuer, clientID, publicBaseURL) primed from the `collectives` table at startup. The
three OIDC handlers (`handleLogin`, `handleOAuthCallback`, `handleLogout`) use the per-host
config instead of the global `s.issuer`/`s.clientID` fields. Sessions are bound to their
collective: `requireAuth` rejects a session whose `CollectiveID` ≠ the current host's
collective. This is a hard gate — see Consequences.

## Consequences

- The `iss` allowlist is the trust boundary between collectives. Tests that prove a c0-realm
  token cannot validate as c1 (cross-realm forgery tests) are mandatory merge gates for the
  `libs/auth` change.
- The web host-binding test (a c0 session cookie presented on the c1 host is rejected) is a
  mandatory merge gate for the web change.
- Concierge (`services/concierge/src/index.ts`) has its own hand-rolled JWT verifier using
  `jose`. It must mirror the same select-by-iss logic and ship with its own cross-realm
  rejection test.
- Until this ADR is implemented, a second collective MUST NOT be provisioned on an
  installation — the existing single-issuer guard fails closed (unknown realm tokens fail),
  but c0 and c1 cannot coexist correctly until both collective-specific JWKS are trusted.

## Alternatives considered

- **N separate authenticators held by callers:** Each caller would re-implement the "which
  issuer is this token?" dispatch logic — exactly the place a cross-realm bug would hide.
  Rejected in favour of centralising the logic in `libs/auth`.
- **Derive collective from `iss` rather than from the `collective_id` claim:** More fragile
  (issuer URL parsing); the existing collective-scoped SQL already keys on the `collective_id`
  claim. The two-factor (trusted realm + correct claim) is strictly safer.

## References

- ADR-0071 (call tokens / signing PEM — stays single-issuer)
- ADR-0103 (installation model — this ADR implements its identity requirement)
- `libs/auth/auth.go` (the implementation home)
