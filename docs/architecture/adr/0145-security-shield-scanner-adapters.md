# ADR-0145 — Security shield: scanner-adapter pattern over River fan-out

**Status:** Accepted
**Implementation:** Implemented (PR #406, S6).
**Date:** 2026-06-30
**Builds on:** ADR-0133 (Skills IDE — the Medallion ladder; shield is the separate, non-metal axis), ADR-0140 (Silver — the River job + queued/running/terminal lifecycle this reuses), ADR-0081 (skill-spec conformance — `libs/skillspec.Finding`, the shape shield findings extend), ADR-0138 (runtime skill injection — Native mode is explicitly gated behind this shield existing)
**Relates:** #347 (S6), #341 (Skills IDE epic), #349 (S8 marketplace — consumes the gate this ADR produces)

---

## Context

ADR-0133 names the shield as the differentiator: an OWASP Agentic Skills Top 10 audit, informational on a Partner's own skills, a hard **gate** on anything imported (S8). It explicitly left two things as slice-level decisions: whether the analyzer ports scanner rules into Go or shells out to an existing scanner, and what the run/storage shape looks like.

Two things settle the shape:

1. **A usable open-source scanner already exists** — [NVIDIA/SkillSpector](https://github.com/NVIDIA/SkillSpector) (Apache 2.0, self-hosted, no account/token required). Its static-analysis stage (regex + AST + YARA + OSV.dev CVE lookups across 68 patterns / 17 categories) runs free and local with `--no-llm`; its optional LLM semantic pass is bring-your-own-key and explicitly opt-in. It's a Python 3.12+/LangGraph CLI — a foreign runtime relative to this Go-and-TS stack, however it's invoked.
2. **Silver (ADR-0140, S3/S4) already built the async substrate this needs.** A scan is the same shape as a Silver run — too slow/external to run inline, no existing sync pattern fits — and Silver already proved out River as the job queue, with a `queued → running → {passed|failed|error}` row lifecycle, an enqueuer/worker split, and a web-side poll/refresh convention (`HX-Trigger: refreshHistory` on start and completion, OOB-disabled trigger button, auto-resume on page load). S6 reuses this wholesale rather than inventing a second async pattern.

Two more things settle *how the gateway reaches SkillSpector*, ruled out deliberately:

- **Not `docker run` as a subprocess of the gateway.** That requires the gateway process to reach a Docker daemon (a mounted socket or DinD) — a pattern that exists **nowhere** in this repo today. No Go service shells out to anything at runtime (`os/exec` appears only in test code), no Dockerfile or compose file mounts `docker.sock`, and no CI workflow runs containers-calling-containers. Docker today is only used to (a) build/push each service's own image and (b) run Postgres/Keycloak/Greenmail as ordinary long-lived infra containers. Reaching into a sibling daemon at request time would be a new infra primitive and a new code pattern simultaneously — avoided.
- **Not SkillSpector's own MCP-server mode**, even though it supports stdio and HTTP/SSE transport for that. MCP-server mode is shaped for an *agent* calling a tool conversationally mid-session; a security gate is a structured one-shot request/response. Standing up and coupling to another service's MCP transport for that is unnecessary surface — there's no existing MCP-client plumbing anywhere in this Go codebase to build on, and no agent is the caller here. Avoided for the same reason as docker-run: it solves a problem this slice doesn't have.

The open question this ADR actually has to answer is **multiplicity**: SkillSpector won't be the only scanner forever (ADR-0133 calls out AST07 update-drift as a gap no scanner fills, and AST05 redirection coverage is worth corroborating across more than one tool). The shield needs a shape that takes a second/third scanner without a rewrite.

## Decision

**1. SkillSpector runs as its own service container — infra, not a subprocess.** A new `security-scanner` entry joins `docker-compose.yml` alongside Postgres/Keycloak/Greenmail: a long-lived container, its own Dockerfile (`python:3.12-slim` base — the same "non-Go runtime baked into one service's own image" tradeoff this team already made for `services/concierge` on `node:20-slim`; every Go service stays untouched on `distroless/static-debian12`). The image bakes in the SkillSpector CLI **and** a small first-party HTTP wrapper (a few dozen lines — FastAPI/Flask is fine) that takes `POST /scan {bundle}` and internally runs `skillspector scan ... --no-llm --format json` via a same-container `subprocess` call, returning the parsed verdict as plain JSON. That inner call is an ordinary process invoking a sibling binary inside its own container — not Docker-in-Docker, not a daemon reach-out; the gateway never touches Docker at all. The gateway calls this wrapper exactly the way it already calls registry/meter/concierge: a plain internal HTTP request (`SECURITY_SCANNER_URL`, following the ADR-0155 service-addressing convention — bind port / peer URL / public-URL-not-needed since nothing external calls it).

**2. The gateway→sidecar hop carries a signed call-token — network isolation is a backstop, not the credential (ADR-0031).** `/scan` is a network surface with no auth of its own by default; anything reaching port 7700 (any container on the compose network in prod, `localhost:7700` in dev) could otherwise trigger arbitrary scans — spawn subprocesses, write attacker-supplied content to disk — for the platform's own security-shield feature to ship that way would be indefensible. ADR-0031 already settled this shape for exactly this situation: a system/background call with no partner JWT in flight (the River worker runs detached from the original HTTP request) mints a short-lived, collective-signed **call-token** (`libs/auth.Signer.Mint`, RS256, `aud=collective:internal/security-scan`) — the identical mechanism notifier→gateway internal dispatch already uses, not a new credential type. The sidecar verifies it as a normal JWT: fetch the gateway's public JWKS (`GET {GATEWAY_URL}/v1/.well-known/jwks.json`, cached via `PyJWT`'s `PyJWKClient`), check signature + audience + expiry. No shared secret to provision or rotate — trust rides the collective's existing signing key, the same key that already backs every other call-token in this system. `/health` stays unauthenticated (a liveness probe, same posture as every Go service's own `/health`).

**3. Shield = a fan-out of independent scanner adapters, not one scan.** A `SecurityScan` run spawns one River job **per registered adapter** (today: one — `skillspector`, reached via the sidecar above), each adapter producing its own `[]skillspec.Finding`-shaped result independently. The parent run is `complete` only once every adapter job has reached a terminal state; the shield verdict is the **worst-case aggregate** across adapters (any adapter flags CRITICAL/HIGH → shield fails, regardless of what the others said). This is the same fan-out-then-join shape used elsewhere in the codebase for "wait on N independent things, judge by worst case" (the adversarial-verify pattern), not a new idiom. A *second* adapter is not required to be another sidecar-and-wrapper — a pure-Go adapter (e.g. the AST07 drift check) just implements the same interface with no HTTP call at all.

**4. Adapter interface — small and Go-native, no scanner-specific leakage upward.**

```go
// SecurityAdapter is one scanner. Adding a scanner means implementing this and
// registering it — nothing else in the fan-out/storage/UI layer changes.
type SecurityAdapter interface {
    Name() string // stable id, persisted per-finding: "skillspector", future: "nvd-cve", "internal-drift"
    // collectiveID rides alongside the bundle (not inside it) so an adapter that
    // needs it for a signed call-token (item 2) doesn't have to reach back into
    // River job args — a pure-Go adapter is free to ignore it.
    Scan(ctx context.Context, bundle SkillBundle, collectiveID string) AdapterResult
}

type AdapterResult struct {
    Status     string              // passed | flagged | error
    RiskScore  int                 // 0-100, adapter's own scale, normalised at aggregation
    Severity   string              // "" | low | medium | high | critical
    Findings   []skillspec.Finding // reuses the existing Field/Message/Severity shape
    Raw        json.RawMessage     // adapter's full native output, stored for debugging/audit
    ErrMessage string              // set when Status == "error"
}
```

`skillspectorAdapter` is the first implementation: a plain `net/http` client `POST`ing the bundle to `SECURITY_SCANNER_URL/scan` and parsing the JSON verdict into `AdapterResult` — no `os/exec`, no Docker awareness, in the gateway at all. The `--no-llm` flag is **not configurable per-run** in S6 — opting a scan into SkillSpector's paid LLM semantic pass is deferred; static-only is the default and only mode until a later slice decides BYOK-for-scanning is worth the spend/consent UX.

**5. River job per adapter, same lifecycle Silver established.**

```go
type SecurityScanArgs struct {
    RunID, SkillID, CollectiveID, CallerID string
    Adapter                                string // which adapter this job runs
}
```

`handleSecurityScanRun` inserts one `skill_security_scans` parent row (status=`queued`) **plus N `skill_security_scan_results` child rows** (one per registered adapter, status=`queued`), enqueues N River jobs, and returns immediately. Each `SecurityScanWorker.Work` runs its one adapter, writes its `skill_security_scan_results` row to a terminal state, and on completing the **last** outstanding child for a run, finalises the parent (worst-case-aggregate verdict, same pattern as Silver's `CompleteRun`). A failed/errored adapter does not fail the whole run by itself — but per the worst-case rule in §1, an adapter that errors is treated as **inconclusive, not clean**, and an inconclusive shield does not pass the S8 import gate (fail-closed, consistent with ADR-0014/ADR-0015 fail-closed conventions elsewhere in this codebase).

**6. Storage — separate tables, not a `kind` value on `skill_evals`.** Grade and shield are explicitly orthogonal per ADR-0133 ("a skill can be Gold and malicious") — they must never be derivable from the same row the way Bronze/Silver/Gold share `skill_evals.kind`. New tables, modeled directly on the Silver migration shape:

```sql
-- Parent: one row per "run security scan" click, joins N adapter results.
CREATE TABLE skill_security_scans (
  id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  skill_id      UUID NOT NULL REFERENCES skills(id) ON DELETE CASCADE,
  collective_id UUID NOT NULL REFERENCES collectives(id) ON DELETE CASCADE,
  status        TEXT NOT NULL CHECK (status IN ('queued','running','clean','flagged','inconclusive')),
  severity      TEXT NOT NULL DEFAULT '', -- worst-case across adapters: low|medium|high|critical
  run_by        UUID REFERENCES partners(id) ON DELETE SET NULL,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  completed_at  TIMESTAMPTZ
);

-- Child: one row per adapter per run.
CREATE TABLE skill_security_scan_results (
  id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  scan_id       UUID NOT NULL REFERENCES skill_security_scans(id) ON DELETE CASCADE,
  adapter       TEXT NOT NULL, -- 'skillspector', future adapters
  status        TEXT NOT NULL CHECK (status IN ('queued','running','passed','flagged','error')),
  risk_score    INTEGER NOT NULL DEFAULT 0,
  severity      TEXT NOT NULL DEFAULT '',
  findings      JSONB NOT NULL DEFAULT '[]', -- []skillspec.Finding-shaped
  raw_output    JSONB NOT NULL DEFAULT '{}', -- adapter's native verdict, for audit
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  completed_at  TIMESTAMPTZ
);
```

Current shield state is **derived from the latest scan's terminal status** (same "derive on read, no denormalised column to go stale" discipline as `SkillGrade`), recomputed on every save per ADR-0133's invalidation requirement — a skill edited after a clean scan reverts to "unscanned" until re-run, exactly like Bronze's re-run affordance.

**7. UI — shield chip beside the grade chip; findings as a new Tests-tab accordion section.** The S1 editor already has the seam: `skill_editor.html`'s `#skill-grade-chip` row carries a hardcoded "Not yet scanned" placeholder badge tagged `ADR-0133, S6` — that becomes the live shield chip (🛡️ Clean / ⚠️ Flagged / ⏳ Scanning / — Unscanned), reusing Silver's poll/OOB-disable/refresh-on-completion convention verbatim. The Tests tab (currently a placeholder pointing at the dev-harness format) gains a **Security** accordion section rendering per-adapter cards — one per `skill_security_scan_results` row, same `alert-success`/`alert-warning`/`alert-destructive` pattern as `fragment_bronze_result` — so a second adapter landing later is automatically one more card, no template restructuring.

**8. Cost and ownership.** Static-only scans (`--no-llm`) are free to run — no metering, no Partner-billed spend, consistent with treating shield checks as safety infrastructure rather than a billable eval. They follow Bronze's "on-demand button" cadence (not on-save) for now, for latency reasons (sidecar round-trip + the scanner's own analysis time), not cost reasons — auto-on-save may be revisited once timing is measured (see Consequences).

## Consequences

**Positive**
- New scanners are additive: implement `SecurityAdapter`, register it, done — no fan-out/storage/UI change. Directly answers "how do we add more scanners easily."
- Reuses River + the queued/running/terminal lifecycle + the web poll convention wholesale; no second async pattern invented.
- Shield and grade stay structurally independent, matching ADR-0133's explicit invariant.
- Static-only-by-default keeps the safety check free and zero-consent, deferring the harder BYOK/consent UX for the optional LLM pass.
- Fail-closed on adapter error (inconclusive ≠ clean) protects the S8 import gate from a scanner outage silently waving imports through.
- No Docker-in-Docker, no docker.sock, no MCP coupling — the gateway only ever makes a plain internal HTTP call, the same pattern it already uses for every other internal dependency. The Docker/MCP surface area is fully contained inside the sidecar's own image build, where it's unremarkable (a container running a CLI baked into itself).

**Costs / deferred**
- A new service container (own Dockerfile, own `docker-compose.yml` entry, a `SECURITY_SCANNER_URL` env var per ADR-0155) — heavier to stand up than "just call a library," but the only realistic way to keep Python out of every Go service's image and Docker out of the gateway process. `services/concierge` on `node:20-slim` is the existing precedent for "one service gets a foreign runtime"; this is the second instance of that tradeoff, not a new category of one.
- One adapter at launch (`skillspector`); the fan-out's value (multiple independent scanners corroborating a verdict) is unrealized until a second adapter is written. AST07 (update-drift) is explicitly **not** covered by any scanner-shaped adapter — it's a different kind of check (compare-over-time, not single-scan), and notably doesn't need the sidecar at all (a pure-Go adapter, no HTTP call) — likely needs its own non-adapter mechanism in a later slice regardless, not forced into this interface.
- Sidecar round-trip + scan latency is unmeasured; if a single-adapter scan takes materially longer than a Silver run, the 10-minute River job timeout convention may need adapter-specific tuning. Worth a quick local timing check before locking in "on-demand button, not on-save."
- `Scan` interface takes a `SkillBundle`, not a raw path — bundle assembly (encrypted body decrypt + frontmatter + resources into a request payload for the sidecar) is new plumbing this ADR assumes but does not fully specify; the implementing PR should confirm whether this reuses the Sovereign composition path (`composeOneSovereignSkill`) or needs its own decrypt-to-payload step, and whether the bundle crosses the gateway→sidecar HTTP boundary as a zip/tar upload or inline JSON.
- CI's `docker/build-push-action` matrix (`release.yml`) needs one more entry for the new sidecar image — mechanical, but a real addition to the release pipeline's surface area.
- **Prod deploy is a separate, hand-maintained surface from dev/CI and does not pick this up automatically.** `infra/prod/compose.yml` (the single-VM stack `deploy.sh`/`DESIRED_VERSION` actually brings up) is its own file, explicitly *not* generated from `docker-compose.yml` — adding a dev compose entry + a CI build-matrix entry is necessary but not sufficient. Landing this in prod requires, in `infra/prod/compose.yml`: a `security-scanner` service block (image `${COLLECTIVE_IMAGE_PREFIX}security-scanner:${COLLECTIVE_IMAGE_TAG}`, its own healthcheck, no host port — internal-only, reached by container name like `logger`/`meter`), and a place in the documented boot order (gateway only needs it *reachable* when a scan runs, not at gateway startup, so it likely doesn't need a hard `depends_on: service_healthy` gate on gateway — but should still have its own healthcheck so the deploy verify-gate can see it's up).  In a single-VM installation (ADR-0076/0111) the Python/LangGraph container shares CPU and memory with every other service, so check its footprint. None of this is exotic (it's the same shape every other service already followed into prod), but it is real, sequenced work the implementing PR must do explicitly — it does not fall out of the dev-compose change.
