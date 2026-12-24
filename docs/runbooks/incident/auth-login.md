<!-- audience: operator -->
# Incident — logins failing / 401s across the app

> **Stub.** First-response commands only; the fix steps are not yet written up.

## Symptom

Nobody can log in, or valid sessions get 401s across the whole app (not one
service). Because identity is cross-cutting, this is its own incident rather than a
row in the hub's per-service table.

## First commands

On a three-layer box ([which box](service-down.md#first--which-box-and-which-channel))
one Keycloak serves both channels, and the host `c0.<domain>` goes to the `edge`
channel, every other host to `prod`. Use the host of the channel that is failing.

```bash
# Is Keycloak up and healthy? (It publishes no port, so ask Docker.)
docker ps -a --filter name=-keycloak- --format '{{.Names}} {{.Status}}'

# Does the public issuer URL resolve through Caddy (what gateway/registry validate against)?
curl -fs https://<host>/auth/realms/<realm>/.well-known/openid-configuration | grep issuer

# Are the JWKS reachable per realm?
curl -fs https://<host>/auth/realms/<realm>/protocol/openid-connect/certs | head -c 200
```

## Suspects to write up

- **Issuer-URL mismatch** — `KC_HTTP_RELATIVE_PATH=/auth` vs `OIDC_ISSUER_URL` in
  the env-file: `/etc/collective/env` on a single-stack box, the failing channel's
  `/etc/collective/prod.env` or `edge.env` on a three-layer box. Keycloak 24 dropped the `/auth` context-root by default.
- **JWKS-prime 404 cascade** on a fresh box — services fail to init when they
  can't fetch JWKS at boot; Caddy must be up first (it terminates the HTTPS the
  gateway validates through).
- **Multi-issuer validation** — gateway and concierge validate across all
  configured issuers (ADR-0104); a missing/extra issuer denies silently.
- **Keycloak datastore** — since ADR-0123 realms + member credentials live in
  Postgres: the `keycloak` schema on a single-stack box, the `keycloak` database
  on a three-layer box. A Postgres fault takes auth down with it.

## Related

- [service-down.md](service-down.md) — the keycloak / gateway / caddy rows
- [../lifecycle/realm-hardening.md](../lifecycle/realm-hardening.md) — realm posture + verify checklist
- [../change/keycloak-postgres-migration.md](../change/keycloak-postgres-migration.md) — the H2→Postgres datastore
