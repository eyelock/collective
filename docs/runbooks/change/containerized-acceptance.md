# Containerized acceptance — run the e2e suite against the prod images

This runbook brings the **production compose stack** up locally from
`infra/prod/compose.yml` (Caddy in HTTP-localhost mode) and runs the e2e suite
against it. It is the B2 slice-1 parity proof (ADR-0076): the same images that
will run on the box, green against the same tutorial chapters.

It also doubles as the per-PR check for anyone touching the Dockerfiles, the
prod compose file, or the build context.

## Prerequisites

- Docker + the compose plugin (`docker compose version`).
- Go + pnpm on the host (the e2e harness runs `tools/migrate` and the test
  scripts natively; only the *services* are containerized).
- A dev signing key: `make dev-keys` (writes `infra/dev/collective-signing.pem`,
  gitignored). gateway + notifier require it (ADR-0071).

## Issuer consistency (no host setup needed)

Services validate the JWT `iss` claim against `OIDC_ISSUER_URL`. The acceptance
overlay pins `KC_HOSTNAME_URL: http://keycloak:8080`, so Keycloak stamps that
issuer regardless of how its token endpoint is reached — the host-run e2e mints
via `http://localhost:8080` (the published port) and the tokens still match
what the in-container services validate. No `/etc/hosts` mapping or sudo is
required.

## 1. Build the images

```sh
make images          # → collective-<svc>:dev for every service image (see deploy-and-rollback.md)
```

Build context is the repo root for every image (Go modules use
`../../{libs,domain,adapters}` replace directives; the node services are members
of the root pnpm workspace). First build pulls the `golang:1.26`, `node:24-slim`,
`distroless/static`, `postgres:16`, `keycloak:24.0`, and `caddy:2` bases and
downloads the Go + pnpm dependency graphs — expect several minutes. Re-builds are
layer-cached.

## 2. Bring the stack up

```sh
export COLLECTIVE_SIGNING_KEY_PEM="$(cat infra/dev/collective-signing.pem)"
cd infra/prod
docker compose -f compose.yml -f compose.acceptance.yml up -d
```

The overlay (`compose.acceptance.yml`) publishes the service + Keycloak +
Postgres ports on the host, reads `env.acceptance`, and forces Caddy into
HTTP-only `:80` mode. Boot order is enforced by healthcheck `depends_on`:
postgres + keycloak healthy → `migrate` one-shot (`goose up`) completes →
registry → gateway → logger / meter / notifier → collective-mcp → concierge →
web → caddy.

Wait for everything healthy:

```sh
docker compose -f compose.yml -f compose.acceptance.yml ps
# all services Up (healthy); the `migrate` one-shot shows Exited (0)
```

Caddy is now serving the UI at `http://localhost/` (HTTP mode).

## 3. Run the e2e suite

The harness uses bare `docker compose ps` / `exec`, so point it at the prod
project from the repo root via `COMPOSE_FILE`:

```sh
cd <repo-root>
export COMPOSE_FILE="$PWD/infra/prod/compose.yml:$PWD/infra/prod/compose.acceptance.yml"
export COMPOSE_ENV_FILES="$PWD/infra/prod/env.acceptance"
export COLLECTIVE_SIGNING_KEY_PEM="$(cat infra/dev/collective-signing.pem)"
# Containerized-topology overrides for the three host/container split points:
export EXPECTED_ISSUER="http://keycloak:8080/realms/c0"
export MOCK_RUNTIME_URL="http://mock-runtime:7600"        # what the gateway dials
export MOCK_RUNTIME_PROBE_URL="http://localhost:7600"     # what the host probes
make test-e2e
# or a single chapter:  make test-e2e-03
```

The default service URLs the harness uses (`localhost:7100/7101/7200/7300`,
`localhost:8080`) are the ports the overlay published, so no per-script override
is needed beyond the three exports above. `make test-e2e` applies migrations
itself (idempotent against the already-migrated DB) and writes
`tests/e2e/last-run.json`.

## 4. Teardown

```sh
cd infra/prod
docker compose -f compose.yml -f compose.acceptance.yml down -v   # -v drops the postgres volume
unset COMPOSE_FILE COLLECTIVE_SIGNING_KEY_PEM
```

## Notes / known interim points

- **HTTP mode only locally.** Prod uses `CADDY_SITE_ADDRESS=<domain>` for
  auto-TLS; the real domain + certs land in B3.
- **Public API ingress map.** Caddy fronts the web UI at the site root for slice
  1. The single-domain routing for the gateway/registry/concierge/meter `/v1`
  APIs (they share prefixes, so they need subdomains or sub-paths) is finalized
  in B3 when DNS lands; the e2e reaches them on published ports here.
- **pgBackRest is a stub** (`backup` profile, inert) until slice 4.
- **The realm.** `KEYCLOAK_REALM_IMPORT=false` by default in `compose.yml` —
  prod does not import the dev realm JSON. The acceptance overlay
  (`compose.acceptance.yml`) turns import ON and mounts `infra/keycloak` so the
  local e2e run has the dev `collective` realm (kai/noor/sam) it needs — that is
  dev material for a local run only, never the box. The **hardened** prod realm
  (no seeded users) is imported via a separate overlay
  (`compose.realm-prod.yml`) on first boot of the box; see
  [realm-hardening.md](/runbooks/lifecycle/realm-hardening.md).
```
