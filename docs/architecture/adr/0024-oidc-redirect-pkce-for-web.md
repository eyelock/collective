# ADR-0024: OIDC authorization-code-with-PKCE for web auth

## Status

Accepted — 2026-05-22

## Context

The CLI uses the OIDC password grant (username/password directly to Keycloak's token endpoint). This works for CLI tools where the user is already typing credentials at a prompt — but it's wrong for browsers:

- Web shouldn't see passwords; password grant pushes them through the app layer.
- Browser-based clients can't keep client secrets confidential — anything in JS is reachable.
- Single sign-on (Keycloak's session cookie) becomes possible with the standard flows.

OIDC offers two flows for browser clients:
- **Implicit flow.** Deprecated; insecure with modern threats.
- **Authorization code flow with PKCE.** Industry standard for public clients (single-page apps and server-rendered apps without client secrets).

## Decision

**OIDC authorization-code flow with PKCE** for the web service's auth.

Flow:
1. User hits `/login` (or any auth-requiring page without a session). Web service generates a random `state` + a PKCE `code_verifier`; computes the SHA-256 `code_challenge`.
2. Browser is redirected to Keycloak's `/auth` endpoint with `client_id=collective-platform`, `redirect_uri=http://localhost:7500/oauth/callback`, `response_type=code`, `state=<random>`, `code_challenge=<sha256_of_verifier>`, `code_challenge_method=S256`.
3. Keycloak authenticates the user (its own login page), redirects back to `/oauth/callback?code=<authcode>&state=<random>`.
4. Web service validates `state`, exchanges `code` + `code_verifier` for an `access_token` via Keycloak's `/token` endpoint.
5. Web service decodes the JWT claims (partner_id, collective_id, preferred_username), creates a server-side session keyed by an HttpOnly cookie. Sliding 30-minute TTL.
6. Subsequent requests look up the session by cookie; calls to gateway carry the JWT in the `Authorization` header.

The existing Keycloak client `collective-platform` already had `standardFlowEnabled: true` and `redirectUris: ["http://localhost:*"]`, so no realm changes were needed.

## Consequences

**Positive:**
- Browser never sees the user's password (Keycloak's login page handles it).
- PKCE protects against authorization-code interception (no client secret needed).
- Server-side session means the JWT never leaves the cookie path — no JS access, no localStorage exposure.
- Future SSO: Keycloak's session cookie means a second Collective service (or third-party SSO-enabled service) can sign in without re-prompting.
- Standard flow — every OIDC IdP works the same way.

**Negative:**
- Session store is in-memory (Phase 2 dev only). Multi-instance deploys need a shared session store (Redis, Postgres, signed cookies). Documented for Phase 3.
- PKCE state needs cleanup (we delete on use; mismatched states 400).
- More moving parts than the CLI's password grant — a real auth flow with a real redirect.

## Alternatives considered

- **Password grant from the web service.** Wrong fit — exposes credentials to the app; deprecated in OAuth 2.1; not how production web apps work.
- **Implicit flow.** Deprecated in OAuth 2.1; insecure.
- **Confidential client with client_secret.** Needs server-side storage of the secret; complicates deploy; PKCE achieves the same security for public clients.

## References

- [`services/web/main.go`](../../../services/web/main.go) — handleLogin, handleOAuthCallback
- ADR-0010 (OIDC + JWT + Keycloak)
- ADR-0023 (htmx web stack)
- [OAuth 2.1 spec for PKCE](https://datatracker.ietf.org/doc/html/draft-ietf-oauth-v2-1)
