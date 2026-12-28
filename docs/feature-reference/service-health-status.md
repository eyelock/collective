# Tutorial 69 — Service-Health Status

**E2E:** `tests/e2e/69-service-health-status.sh`
**ADR:** [0174](../architecture/adr/0174-service-health-status-surface.md)

---

## What this covers

`GET /v1/status` on the gateway fans out to every key internal service's own
`GET /health` (plus a direct Postgres ping and a Keycloak liveness probe) and
shapes the response by caller identity — the same underlying check, two
response shapes:

- **Anonymous / non-admin** — bare `OK`/`Bad` per service. No version, no URL,
  no error detail, no latency — nothing an unauthenticated caller can use for
  recon. The answer comes from a recent result shared between these callers,
  reused for 5 seconds; calls that arrive together wait for one round of checks.
- **`collective:admin`** (ADR-0015 permission slug) — full detail per
  service: `reachable`, `status` (`OK`/`Bad`), `http_status`, `latency_ms`,
  and `error` where the check failed. The check is run live for each call.

Nine key services: `registry, meter, notifier, concierge, collective-mcp,
web, security-scanner, postgres, keycloak`. Each check runs concurrently and
independently — one dead dependency degrades only its own row, never the
whole endpoint (2s per-check timeout).

This makes a missing sidecar visible before a feature that needs it fails (#554).

## Where it surfaces

About page, Live status tab listing service health.

![About page, Live status tab listing service health](images/service-health-status-about.png)

About page, Code and endpoints tab.

![About page, Code and endpoints tab](images/service-health-status-about-identity.png)

`/about` (`services/web`) combines the existing code-identity block
(version/commit/branch/URLs, admin-only registry/concierge/security-scanner
mesh addresses) with a live status panel driven by this API. The panel polls
`GET /about/status` every 30 seconds (`hx-trigger="load, every 30s"`) — a
stopped sidecar flips its row within one refresh interval, plus up to 5 seconds
for a viewer who is not a collective admin. Web forwards the
caller's own session token to the gateway and renders whichever shape comes
back; it never re-derives the anonymous/admin decision itself.

---

## Guards enforced

| Rule | Where |
|---|---|
| `collective:admin` required for detail | Gateway (`s.perms.HasPermission`, ADR-0015) |
| Auth failure (missing/expired/invalid token) → anonymous tier, not an error | `Authenticator.TryIdentify` |
| Permission-check error → anonymous tier, never admin-by-default | `callerIsCollectiveAdmin` fail-closed |
| Anonymous shape never carries latency/http_status/error/reachable keys | `handleStatus` renders a bare `map[string]string`, not a partial detail object |
| One dead service never blocks the others | Fan-out with per-check 2s timeout, parallel goroutines |

---

## Walkthrough

```bash
# Anonymous — bare OK/Bad
curl -s http://localhost:7100/v1/status
# {"registry":"OK","meter":"OK",...,"security-scanner":"OK",...}

# Collective admin — full detail
curl -s -H "Authorization: Bearer $KAI_TOKEN" http://localhost:7100/v1/status
# [{"service":"registry","status":"OK","reachable":true,"http_status":200,"latency_ms":4}, ...]
```

The web UI shows the same two shapes at `/about` — an anonymous/non-admin
visitor sees a plain OK/Bad list; a collective admin sees the full table with
latency and the service's own reported error.
