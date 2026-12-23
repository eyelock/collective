<!-- audience: operator -->
# Incident — logins failing / 401s across the app

> **Stub.** First-response commands only; the fix steps are not yet written up.

## Symptom

Nobody can log in, or valid sessions get 401s across the whole app (not one
service). Because identity is cross-cutting, this is its own incident rather than a
row in the hub's per-service table.

## First commands

```bash
# Is Keycloak serving its discovery doc?
curl -fs localhost:8080/auth/realms/master/.well-known/openid-configuration | grep -q issuer && echo OK

# Does the public issuer URL resolve through Caddy (what gateway/registry validate against)?
curl -fs https://<host>/auth/realms/<realm>/.well-known/openid-configuration | grep issuer

# Are the JWKS reachable per realm?
curl -fs https://<host>/auth/realms/<realm>/protocol/openid-connect/certs | head -c 200
```

## Suspects to write up

- **Issuer-URL mismatch** — `KC_HTTP_RELATIVE_PATH=/auth` vs `OIDC_ISSUER_URL` in
  `/etc/collective/env`. Keycloak 24 dropped the `/auth` context-root by default.
- **JWKS-prime 404 cascade** on a fresh box — services fail to init when they
  can't fetch JWKS at boot; Caddy must be up first (it terminates the HTTPS the
  gateway validates through).
- **Multi-issuer validation** — gateway and concierge validate across all
  configured issuers (ADR-0104); a missing/extra issuer denies silently.
- **Keycloak datastore** — since ADR-0123 realms + member credentials live in the
  Postgres `keycloak` schema; a Postgres fault takes auth down with it.

## Related

- [service-down.md](service-down.md) — the keycloak / gateway / caddy rows
- [../lifecycle/realm-hardening.md](../lifecycle/realm-hardening.md) — realm posture + verify checklist
- [../change/keycloak-postgres-migration.md](../change/keycloak-postgres-migration.md) — the H2→Postgres datastore
