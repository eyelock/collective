# Tutorial 70 — External skill import: update lifecycle (drift, shadow re-scan, eval interop)

**E2E:** `tests/e2e/70-external-skill-drift-lifecycle.sh`
**ADR:** [0181](../architecture/adr/0181-external-skill-import-update-lifecycle.md) (this feature), builds on [0152](../architecture/adr/0152-external-skill-import-git-source.md) (slice 1: fetch/quarantine/honesty/re-import), [0146](../architecture/adr/0146-gold-continuous-regression-drift-alerting.md) (the forced-sweep-tick pattern this reuses for shadow-scan dispatch), [0145](../architecture/adr/0145-security-shield-scanner-adapters.md) (the shield fan-out reused unmodified), [0140](../architecture/adr/0140-silver-grade-on-demand-eval-loop.md) (the evals.json shape slice 4 validates against), [0148](../architecture/adr/0148-grade-shield-lifecycle-invalidation.md) (the content-hash staleness that makes grade invalidation on promotion automatic)
**PRD:** issue #407 (items 2-4), part of epic #341

---

Import a skill from git form with the not-monitored notice.

![Import a skill from git form with the not-monitored notice](images/external-skill-drift-lifecycle-import.png)

Security shield panel with Run security scan.

![Security shield panel with Run security scan](images/external-skill-drift-lifecycle-security.png)

## What this covers

ADR-0152 (tutorial 66) shipped the frozen-snapshot import: fetch once,
validate, shield-scan, never watch the source again. Its own §5 named three
things it deliberately deferred — this feature builds all three:

1. **Update detection (slice 2).** A registry-owned poll (plus an on-demand
   `check-update` endpoint) re-resolves each import's recorded ref and
   records real drift when upstream has moved — rate-limited two ways (a
   per-import floor, a per-tick cap) so no setting or Partner action can turn
   Collective into an unbounded polling load against an upstream host. A
   commit-SHA-pinned import is excluded entirely — pinning is a deliberate,
   labeled opt-out of monitoring.
2. **Shadow re-scan + zero-downtime promotion (slice 3).** The moment drift
   is detected, the candidate content is staged and shield-scanned in the
   background — *before* the Partner decides anything. If it's clean,
   re-import takes it as a draft carrying that scan: no re-fetch (what was
   scanned is byte-for-byte what the draft holds), no re-quarantine, live
   keeps serving and `import_status` never leaves `'active'`. Decay makes a stale shadow verdict structurally
   impossible to promote: the moment upstream moves again, the old candidate
   and its scan are invalidated in the same transaction that records the new
   drift.
3. **Foreign eval-suite interop (slice 4).** Most external skills aren't
   actually "foreign" — ADR-0140 already adopted the agentskills.io
   `evals.json` shape as Collective's own canonical format. A conformant
   `evals/evals.json` in the source repo is validated and carried straight
   through; a small set of near-miss shapes (`input`/`expected`/`criteria`)
   get a deterministic field-rename; anything else is named and skipped,
   never silently dropped. A Partner's own authored evals always win — never
   silently overwritten by upstream's.

## Update detection

```
POST /v1/workspaces/{slug}/skills/{id}/check-update
```

Re-resolves the import's recorded `source_ref` right now (a branch/tag name,
or a no-op if pinned to a full commit SHA) and reconciles it against
`resolved_commit`. Response:

```json
{"status": "checked", "monitored": true, "update_available": true,
 "drift_commit": "<sha>", "drift_commit_short": "<short>", "drift_detected_at": "..."}
```

A pinned import answers instead with `{"status": "pinned", "monitored": false, "reason": "..."}`
without touching the network at all. The same check runs automatically on a
schedule (env-configurable interval; production default an hour), with a
per-import floor (`DRIFT_CHECK_MIN_INTERVAL_SECONDS`, default 6h) and a
per-tick cap independent of the on-demand endpoint's own, shorter floor
(`DRIFT_MANUAL_CHECK_MIN_INTERVAL_SECONDS`, default 15min) — a manual click
can't bypass the rate limit that protects the upstream host, it just has a
tighter one of its own since it's Partner-initiated and per-import.

## Shadow re-scan and promotion

The instant a check observes real drift, the candidate commit's content is
fetched and statically validated (the same gate a fresh import clears), then
staged into `skill_external_imports`' `candidate_*` columns — encrypted the
same way live skill bodies are, never touching the live skill row. A shadow
shield scan (`skill_security_scans.is_shadow = true`) runs against that
staged content, completely independent of the skill's own live shield
status: the rollup that computes a skill's displayed shield badge explicitly
excludes shadow rows, so a clean shadow verdict on a *candidate* can never
read as the live skill's own audited-clean state before the update is taken.

Re-import of an active skill checks first: is there a `'resolved'` candidate
whose shadow scan came back `'clean'`? If so, it takes that exact staged
content as a new **draft** version — no re-fetch, no re-validation, no
re-quarantine — and flips the scan's `is_shadow` to `false`, making it the
draft's scan. Live keeps serving what it already runs and `import_status` stays
`'active'`; the owner (`skill:publish`) makes the draft live
([ADR-0186](../architecture/adr/0186-immutable-skill-versions.md) §7).

The candidate is fetched and scanned again instead when there is nothing
eligible to promote (no candidate staged yet, the shadow verdict was flagged,
or it decayed), when the caller names a `source_ref`, or when the candidate's
evals differ from the skill's own, so its scan examined content the draft
would not hold. For an active skill that fetch becomes a draft too. Only a
skill still `'scanning'` or `'rejected'` takes ADR-0152's original
overwrite-and-quarantine path (see
[Re-import](external-skill-import.md#re-import)).

**Decay.** The moment a later check observes upstream has moved again —
forward, backward, or a re-pointed tag — the previous drift commit, staged
candidate, and shadow scan are all invalidated in the same database
transaction that records the new drift. There is no window where an old
shadow verdict can attach to a newer `drift_commit`.

**Static-conformance failures short-circuit.** A candidate that fails the
same static gate a fresh import would fail never reaches the shield at all —
it's recorded immediately as a resolved, flagged verdict (`adapter =
'skillspec-static'`), and its staged content is cleared. There is nothing
for re-import to promote; it falls back to the normal path, which will hit
the identical static failure and report it the same way ADR-0152 already
does.

**Grades and the shield follow the live version.** Taking an update changes
neither: the live version and its grade stay as they are. Once the draft is
made live, the skill shows the evidence that content has earned — the clean
scan it carries, and any Bronze or Silver run on the draft; a grade earned only
by the previous version reads stale (ADR-0148). Gold re-proves whatever is live
on its normal schedule.

## Foreign eval-suite interop

An external repo's `evals/evals.json`, if present, is read alongside
`SKILL.md`. On first import, a valid suite is written unconditionally (there
is nothing to clobber yet). On re-import or promotion, it's applied **only
when the skill currently has no evals of its own** — a Partner's authored
evals always win, silently and unconditionally. The import/re-import
response names what happened:

```json
"eval_import": {"found": true, "usable": true, "translated": false, "case_count": 1}
```

or, for a near-miss shape (`input`/`expected`/`criteria` instead of the
canonical field names):

```json
"eval_import": {"found": true, "usable": true, "translated": true, "case_count": 1}
```

or, for a genuinely unrecognized format:

```json
"eval_import": {"found": true, "usable": false, "case_count": 2,
                 "note": "2 eval-like entries found in the source repo but not translated — author evals for this skill directly"}
```

## What this deliberately does not do

- **No interactive keep-or-adopt UI.** The rule (never clobber) is absolute
  and silent; there is no diff view or explicit "adopt upstream's evals
  instead" choice yet. Named as the next increment in ADR-0181, not built
  here.
- **No webhook-driven detection.** Polling only — a GitHub-specific webhook
  path would special-case one host family against the any-git-host stance
  ADR-0152 already set.
- **No compromise-advisory feed for pinned imports.** A SHA-pinned import is
  a labeled opt-out of monitoring, not silently invisible — but there is
  still no signal if that pinned commit's upstream source is later found
  compromised. That needs a different data source (an advisory/blocklist
  feed), not a git poll.

## How it's tested

`tests/e2e/70-external-skill-drift-lifecycle.sh` drives the whole lifecycle
live: import a skill (with a conformant `evals/evals.json`) from a local git
fixture, advance the fixture, call `check-update` for real drift detection,
force a shadow-scan-dispatch tick (`POST /v1/internal/shadow-scan-dispatch`,
token-gated the same way chapter 64 forces a Gold sweep tick instead of
waiting on the hourly PeriodicJob), and assert the shadow scan resolves
clean and re-import reports `"promoted": true` with `import_status` never
leaving `'active'`. Decay is proven by drifting twice before acting — the
final promoted content is the *second* drift's, never the first's. The
static-failure short-circuit, the SHA-pinned exemption, the near-miss eval
mapping, the unrecognized-format skip, and the never-clobber rule are each
exercised directly.

Whether drift is new depends on the SQL `RETURNING` clause of the drift-check
query, which a unit test against a fake store cannot exercise, so T70.6
(candidate staging completes) asserts it against a real database.
