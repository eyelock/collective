# Production realm template

`realm-template-prod.json` is the **hardened** realm template for all production collectives
(Phase 5, Track B4). It is the dev realm (`../../keycloak/realm-c0.json`) with the dev
personas and credentials removed and the posture tightened.

> The file carries **no JSON comments** on purpose: Keycloak's realm importer rejects unknown
> fields (a `_comment` key fails the import). The "what / why" lives here and in the runbook.

**Contains:** both clients (`collective-platform`, `mcp-inspector`) with all three JWT-attribute
mappers (`partner_id` / `partner_role` / `collective_id`) + the audience mapper, so the JWT
pipeline and `provision-partner direct` work on a fresh import with no manual mapper setup.

**Omits:** the `users` array is empty — no seeded personas, no dev credentials.

**Hardens:** `registrationAllowed: false`, brute-force protection on, password-reset /
username-edit off, `sslRequired: external`, access-token lifespan 15m.

**Parameterised:** `realm` / `displayName` use `${KC_REALM_NAME}` (the collective slug, e.g.
`c0`). `redirectUris` / `webOrigins` use `${KC_PARTNER_REDIRECT_URIS}` / `${KC_PARTNER_WEB_ORIGINS}`.
All three are resolved by `gen-realms.sh` via `envsubst` before import — never left as placeholders.

**The one thing the import cannot carry:** `unmanagedAttributePolicy=ADMIN_EDIT` lives on the
`/users/profile` endpoint, not the realm representation (setting it on the realm rep 400s). Run
`provision-partner realm-init` once after first boot.

**Generated realm files:** `gen-realms.sh` expands this template into `import/realm-c0.json`,
`import/realm-c1.json`, etc. (one per collective slug). The `import/` subdir is what
`compose.realm-prod.yml` mounts — Keycloak imports EVERY `*.json` in the mounted dir, so the
template itself must never sit in it (its literal `${KC_REALM_NAME}` fails Keycloak's
ReservedCharValidator and crashes the server). Generated files are gitignored — they contain
the real installation domain.

Import it:

```sh
# 1. Generate realm files for each collective
INSTALLATION_DOMAIN=collectives.example.com ./gen-realms.sh

# 2. Start Keycloak with the import overlay
docker compose -f ../compose.yml -f ../compose.realm-prod.yml up -d keycloak
```

Full procedure, lockdown posture, and the verification checklist:
[`docs/runbooks/lifecycle/realm-hardening.md`](../../../docs/runbooks/lifecycle/realm-hardening.md).
