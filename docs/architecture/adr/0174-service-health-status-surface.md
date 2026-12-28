# ADR-0174 — Service-health status surface: anonymous OK/Bad, admin detail, one endpoint

**Status:** Accepted
**Date:** 2026-07-11
**Follows:** [ADR-0155](0155-service-addressing-convention.md) (service addressing), [ADR-0015](0015-rbac-schema-permission-slugs-not-roles.md) (RBAC permission slugs), [ADR-0163](0163-three-layer-box-release-channels-external-idp.md) (shared infra vs per-channel services)
**Relates:** #555 (this build)

---

## Context

A missing service, such as a sidecar, should be visible before a feature depends on it. Nothing on the installation could say whether any key internal
service was actually reachable — `/about` shows code identity (version/commit/branch)
but has never carried a health signal. This ADR settles the questions #555's acceptance
criteria required answered before build: which services count as "key," what the
two auth tiers see, and push vs. poll for the live panel.

## Decision

### 1. One endpoint, two response shapes gated by caller identity

`GET /v1/status` on the gateway. No separate anonymous/admin paths — the handler
first resolves whether the caller is a `collective:admin` (ADR-0015 permission slug,
checked via `s.perms.HasPermission`, never a local role-name comparison), then runs
the same fan-out health check for both tiers and shapes the response. An admin gets a
live check on every call. Every other caller is answered from one recent result,
shared between them and reused for 5 seconds; calls that arrive together wait for one
round of checks (section 6). The tiers therefore report the same checks, though the
shared answer can be a few seconds behind an admin's. Resolution is still fail-closed:
an unauthenticated or non-admin caller — including a token that fails verification — gets the anonymous shape, never a
500 or a partial-detail leak.

Auth on this endpoint is **optional, not required** (unlike every other `authn.Middleware`-
wrapped route) — a `Authenticator.TryIdentify` helper attempts verification and reports
`ok=false` on any failure (missing header, expired token, wrong issuer) rather than
writing 401, since the anonymous tier is a legitimate, intended caller here, not an
error case.

- **Anonymous:** `{"registry":"OK","meter":"Bad",...}` — bare `OK`/`Bad` per service.
  No version, no URL, no error string, no latency number. Nothing an unauthenticated
  caller can use for recon (matches the `#216/#274` host-leak discipline already
  applied to `/about`: never give an anonymous caller data scoped to internal topology).
- **Authenticated collective admin:** full detail per service — `reachable`,
  the service's own `/health` response code + body where it replied, `latency_ms`,
  and `error` when the check failed. Still fail-closed on the auth check itself: if
  `HasPermission` errors, treat as non-admin rather than admin-by-default.

### 2. Which services count as "key" — the issue's list, unchanged

`registry, meter, notifier, concierge, collective-mcp, web, security-scanner, postgres,
keycloak`. Nine checks, each independent — one dead service never blocks the others'
results (a single slow/hung dependency degrades to that one row reading Bad, not a
timeout on the whole endpoint). Each Go/TS service check hits its own `GET /health`
(all nine already expose one — this ADR adds zero new health endpoints, it only adds
a caller that polls the ones that already exist). Postgres is checked via the gateway's
own `pgxpool.Pool.Ping` (no separate hop). Keycloak is checked via an unauthenticated
`GET {KEYCLOAK_URL}/realms/master` (standard Keycloak liveness probe, no admin token
needed — keeping this check as cheap and dependency-free as the others).

### 3. Addressing — every check uses the gateway's own peer-URL env vars (ADR-0155)

The gateway already resolves `REGISTRY_URL` and `SECURITY_SCANNER_URL`. This ADR adds
the four still-missing peer URLs it needs to reach the rest of the "key service" list:
`METER_URL`, `NOTIFIER_URL`, `CONCIERGE_URL`, `COLLECTIVE_MCP_URL`, `WEB_URL` — all
following the existing `getenv(NAME, "http://localhost:<port>")` convention, zero-config
in dev. `KEYCLOAK_URL` is already read for the provisioner client and is reused as-is.
On the three-layer box (ADR-0163) these resolve to each channel's own peer addresses;
shared-infra services (security-scanner, postgres, keycloak) resolve to the shared
layer's addresses — the status page therefore reflects "this channel + the shared
layer it depends on," matching #555's acceptance note, without any code branching on
which channel it's running in (the env vars already carry that distinction).

### 4. Live update: poll, not push

The `/about` panel polls `/v1/status` on a fixed interval (30s) via a plain HTMX
`hx-trigger="load, every 30s"` fragment swap — not SSE. ADR-0141's SSE substrate exists
for outbox-signalled domain events (a message posted, a review turned); a health check
has no natural "event" to signal on other than the check itself running, so a periodic
poll is the honest mechanism, not an artificial signal wired just to justify SSE. A
30s interval satisfies the acceptance criterion ("flips within one refresh interval")
without adding load — nine cheap `/health` calls every 30s is negligible compared to
the SSE hub's job of fanning out real domain events to many open connections.

### 5. Fail-closed shape on every branch

- Auth check errors → treated as anonymous, not admin.
- A single service's check erroring or timing out (2s timeout per check, matching the
  existing `registryClient`/`partyClient` convention already used elsewhere in the
  gateway) → that service reads `Bad`/`reachable:false`, the endpoint still returns 200
  with the other eight services' real results — a dead dependency must never make the
  status page itself unavailable.

### 6. A shared result for callers who are not admins

The status of the installation is the same for every caller who is not an admin, so
one round of checks can answer many of them. The gateway keeps the latest round in
memory and runs a new one on the first such call after it is 5 seconds old. A round
is not cancelled when the call that started it goes away, since other calls read its
result. Each gateway process keeps its own result. 5 seconds is well inside the
`/about` panel's 30-second poll.

## Consequences

- A service silently dropped from a channel's env is visible on
  `/about` within 30 seconds of the page being open, to both an anonymous visitor
  (OK/Bad, up to 5 seconds later) and an admin (which service, what error).
- A change in a service's health can take up to 5 seconds to reach callers who are
  not admins.
- Nine outbound HTTP calls per status check; bounded by the 2s per-check timeout and
  parallelized (fan-out, not serial), so the endpoint's worst-case latency is ~2s
  (slowest single check), not ~18s (sum of all nine).
- No new database tables, no new permission slug — reuses the existing `collective:admin`
  slug already used for member-offboarding and other collective-admin-gated actions.
- `/about` becomes the combined "code identity + live health" page per #555's redesign
  scope; no other page's silhouette changes.
