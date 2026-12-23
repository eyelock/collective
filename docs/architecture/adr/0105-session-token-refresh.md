# ADR-0105 — OIDC session token refresh and lifetime cap

**Status:** Accepted  
**Date:** 2026-06-13  
**Closes:** #219

---

## Context

The web BFF manages server-side sessions keyed by an opaque cookie. At login
(`handleOAuthCallback`) it exchanges the OIDC auth code for an access token and
discarded the rest of the Keycloak token response, storing only the access token
in the session.

Three bugs resulted:

1. **Wrap-without-refresh.** The Keycloak realm configures `accessTokenLifespan
   = 900s` (15 minutes). The session stored the access token but never refreshed
   it, so every BFF call made after the 15-minute window carried an expired
   credential. Downstream services (gateway, registry) accepted it only because
   their JWKS validation had a clock-skew window; once that closed the calls
   started returning 401.

2. **Sliding session forever.** `getSession` reset `Expires` to
   `now + 30 minutes` on every read, making sessions effectively permanent for
   active users regardless of whether the underlying OIDC session was still
   valid.

3. **Cookie lifetime mismatch.** The cookie `MaxAge` was hardcoded to the same
   30-minute sliding constant rather than the refresh token's actual lifetime
   (`ssoSessionMaxLifespan = 36000s` from the realm).

The same `getSession`/`newSession` path was used by member sessions
(ADR-0045) — gateway-minted JWTs for invited Associates. Member sessions are
not Keycloak sessions and have no refresh token; they must follow a different
lifecycle.

---

## Decision

### 1. Store the refresh token and access-token expiry

`handleOAuthCallback` now captures the full token response:

- `refresh_token` → stored in `sess.RefreshToken`
- `expires_in` → used to compute `sess.TokenExpiry` (access token's wall-clock
  expiry)
- `refresh_expires_in` → sets `sess.Expires` (the server-side session cap) and
  the cookie `MaxAge`

### 2. Proactive refresh in `requireAuth`

Before serving any authenticated request, `requireAuth` checks whether the
access token expires within 30 seconds. When it does (and the session holds a
refresh token), `tryRefreshToken` is called:

- POSTs `grant_type=refresh_token` to the **per-collective issuer** resolved
  from the request context (ADR-0104 host routing — never the global
  `OIDC_ISSUER_URL`).
- On success: updates `sess.AccessToken`, `sess.RefreshToken`, `sess.TokenExpiry`,
  `sess.Expires` and rewrites the cookie `MaxAge` to the new refresh token's
  remaining lifetime.
- On failure (any non-200, network error, or malformed response): drops the
  session, clears the cookie, and redirects to `/login`. The user re-authenticates
  from a clean state rather than seeing a cryptic upstream 401.

### 3. Downstream-401 helper (`on401FromUpstream`)

Handlers that detect a 401 from a gateway or registry call (edge cases where
a token expired mid-request despite the proactive refresh) call
`s.on401FromUpstream(w, r)`. This:

- Drops the session (using the session ID stored in context by `requireAuth`).
- Clears the cookie.
- For plain requests: HTTP 302 to `/login?next=<current path>`.
- For htmx requests (`HX-Request: true`): HTTP 200 with `HX-Redirect` so the
  partial-render path navigates the full page rather than swapping a fragment
  with a login form.

The session ID is propagated via `sessionIDCtxKey{}` in context by `requireAuth`
so handlers never need to know the cookie value.

### 4. Session lifetime cap — no more sliding expiry

`getSession` no longer resets `Expires` on every call. Sessions now expire at:

- **OIDC sessions:** `now + refresh_expires_in` from the token response (or
  `sessionTTL` fallback in dev where `refresh_expires_in` may be absent). Each
  successful refresh extends `Expires` to the new refresh token's lifetime.
- **Member sessions (ADR-0045):** the member JWT's own `exp` claim, parsed by
  `tokenExpiry()` from the raw token without re-verifying the signature (the
  token was already verified at activation). There is no refresh path for member
  sessions — their long-lived gateway JWT (12 h default) expires the session
  naturally.

### 5. `tokenExpiry` utility

A `tokenExpiry(raw string) time.Time` helper base64-decodes the JWT payload
and extracts the `exp` claim without signature verification. Used for:

- Computing the initial access-token `TokenExpiry` from the callback token when
  `expires_in` is absent or zero.
- Computing member session expiry from the gateway-minted credential.

---

## Realm numbers (production)

From `infra/prod/keycloak/realm-template-prod.json`:

| Setting | Value | Meaning |
|---|---|---|
| `accessTokenLifespan` | 900 s | Access token valid 15 min |
| `ssoSessionIdleTimeout` | 1800 s | Refresh token idle window 30 min |
| `ssoSessionMaxLifespan` | 36000 s | Session hard cap 10 h |

The session `Expires` field is now bounded by `ssoSessionMaxLifespan` (10 h),
matching what Keycloak itself enforces on the refresh token.

---

## Member session audit (ADR-0045)

Member sessions were affected by the same wrap-without-refresh pattern in a
different way: `newSession` set `Expires = now + sessionTTL` (30 min), but the
member token is valid for 12 hours. The session expired from the server's
perspective before the token did, logging members out after 30 minutes of
inactivity.

Fixed: `handlePublicActivate` now passes the member token's `exp` (from
`tokenExpiry()`) as both `tokenExpiry` and `expires` to `newSession`. The
cookie `MaxAge` is derived from the same value. Member sessions last for the
full token lifetime without sliding.

---

## Consequences

- A user who stays logged in continuously will refresh their OIDC token
  transparently. They are logged out only when the Keycloak SSO session expires
  (10 h max) or when they log out explicitly.
- A user who closes the browser and returns before the cookie expires will be
  re-authenticated if the session is still server-side live and the refresh
  token is valid; otherwise they re-login cleanly.
- Member sessions (Associates) now correctly last 12 hours without sliding.
- Any handler that receives a 401 from upstream should call
  `s.on401FromUpstream(w, r)` and return. This is the established pattern;
  the concierge handler is the first consumer.
- The `sessionTTL` constant is now a fallback only; it no longer governs normal
  OIDC session lifetime.
