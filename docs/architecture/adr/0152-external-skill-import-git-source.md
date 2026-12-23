# ADR-0152 — External skill import: git-source tracking, static-conformance-gated (S8b slice 1)

**Status:** Accepted
**Implementation:** Implemented (slice 1; PRs #407/#412) — S8b of epic #341, issue #407. **Amended** (0.6-closeout H3, issue #425) — see §6, honesty pass: loud provenance everywhere, a re-import path, and rejection now names the failing finding instead of deleting the row.
**Date:** 2026-07-02
**Builds on:** ADR-0133 (Skills IDE — names external import as a deferred v1+ tier, gated by the security shield; "no clean shield → no install"), ADR-0156 (Bronze — the static-conformance + smoke-run gate this reuses unmodified), ADR-0145 (security shield — the scanner-adapter fan-out this reuses unmodified), ADR-0147 (internal marketplace copy-on-approve — the sibling import path this deliberately does NOT reuse the approval mechanic of, since there is no internal owner to approve an external source), ADR-0062 (per-workspace-encrypted skill bodies — the crypto boundary the fetched content crosses on insert), ADR-0161 (marketplace permission card — the browse-card provenance line §6 reuses the same wording of)
**Relates:** script execution (parked, unresolved — the reason script-bearing external skills stay static-conformance-only here), ADR-0003 (external tools stay external), ADR-0025 (build on the existing toolchain, don't reinvent)

---

## Context

Issue #407 names four materially independent pieces under the S8b umbrella: (1) importing an external skill and tracking its source, (2) detecting when the upstream changes, (3) re-scanning on every update, and (4) translating a foreign eval suite into this platform's `evals.json` shape. Building all four together — before any of them has shipped and been used — repeats the mistake the epic already corrected once (S2-S4 broke "Silver" into on-demand-eval → trigger-eval rather than shipping the whole grade ladder blind). This ADR scopes **slice 1 only**: get an external skill in, tracked, and safely gated. Slices 2-4 (update detection, re-scan-on-update, eval-suite interop) are named here as explicit follow-ons with their own ADRs, not designed yet.

Two things make external import a different trust shape than S8's internal marketplace (ADR-0147), not a variant of it:

1. **There is no owner to approve.** S8's copy-on-approve gate is "the skill's owner decides" — a real Partner accountable for what they authored. An external git repo has no such party in this system. ADR-0133 §2 anticipated exactly this: *"on an imported skill [the shield] is a gate (no clean shield → no install)"* — a hard, automated gate replaces the human approval S8 used, because there is no human on the other side to ask.
2. **The content is genuinely untrusted at fetch time.** S8 copies a skill this platform already computed a grade/shield for. An external git URL could contain anything — this is the first time the platform fetches and parses content it did not originate and no Partner here authored. Script execution on this content is explicitly out of scope until the D1 sandbox design lands (parked, unresolved) — consistent with ADR-0133 §4's existing stance that scripts run client-side, never platform-side, until then.

## Decision

**Import is: fetch by git URL → parse → validate statically → insert as quarantined → scan → promote-or-reject.** No live link back to the source after that point (matching ADR-0147's copy semantics, for the same reason: a moving external target the platform doesn't control is a worse trust story than a frozen, house-graded copy).

### 1. Fetch — an in-process git client (go-git), any host, no vendor-specific API

The importer supplies a git URL (`https://` or `git@`-style), an optional ref (branch/tag/commit; default the remote's HEAD), and an optional in-repo path to the skill directory (default: repo root). `services/gateway` runs on `distroless/static-debian12:nonroot` (no shell, no installable packages, no `git` binary — confirmed against `services/gateway/Dockerfile`) — shelling out to a `git` CLI is not available in that runtime, so the fetch uses **go-git** (`github.com/go-git/go-git`, a pure-Go, in-process git implementation with no external binary or CGO dependency) to do a shallow clone into an in-memory or scratch-tmpfs filesystem, then reads `<path>/SKILL.md` (or `SKILL.md` at repo root). This is still a **generic git client**, not a GitHub-API integration — go-git speaks the git wire protocol directly, so it works identically against github.com, a self-hosted GitHub Enterprise instance, GitLab, Gitea, Bitbucket, or a bare git server, with zero hosting-provider-specific code. Pulling in go-git (rather than reinventing clone/fetch) is the ADR-0025 call here; keeping the gateway's distroless, no-external-binary posture intact is the ADR-0003-flavored constraint that ruled out shelling out.

The resolved **commit SHA** (the clone's `HEAD` after checkout) is the version this ADR tracks — not the ref string the importer typed (a branch name is a moving pointer; the SHA is what was actually fetched and graded).

A fetch failure (bad URL, network error, no SKILL.md at the resolved path, clone timeout) fails the whole import with a specific reason surfaced to the importer — no partial/silent state.

### 2. Static validation — the same gate Bronze already has, run before anything is persisted

The fetched frontmatter + body run through `libs/skillspec.ValidateParts` (the exact function Bronze's own save-time gate calls) before any database write. A skill that fails skillspec conformance is rejected outright, same as an authored skill would be — external origin does not relax the bar, if anything it should meet the same floor a Partner's own skill must clear to save.

### 3. Insert quarantined, scan, promote-or-reject — the shield is a hard automated gate

Unlike S8 (where the copy is immediately a normal, usable skill), an external import inserts the `skills` row in a new **`import_status`** state before the shield scan has run:

```sql
ALTER TABLE skills ADD COLUMN import_status TEXT NOT NULL DEFAULT 'native' CHECK (
  import_status IN ('native', 'scanning', 'active', 'rejected')
);
```

`'native'` (the default) is every skill authored directly in the IDE or copied via S8 — unaffected by this ADR. An external import inserts as `'scanning'`, immediately enqueues the existing security scan fan-out (`securityScanStore.InsertScan`, ADR-0145, unmodified) against the new skill id, and is excluded from every surface a normal skill appears on — agent-attach pickers, the skill list's default view, marketplace listing eligibility — until scan completion flips it:

- **Scan terminal + `clean`** → `import_status = 'active'`. The skill behaves exactly like any other from this point on (editable, attachable, eligible for Bronze/Silver/Gold like a native skill — this ADR does not special-case its ongoing lifecycle).
- **Scan terminal + `flagged`/`inconclusive`** → `import_status = 'rejected'`, and the row (plus its now-orphaned scan rows) is deleted outright. Nothing attached to a `'scanning'` skill (it was excluded from every attach surface by construction), so there is no dangling reference to clean up, and there is no manual-override path in this slice — ADR-0133's "no clean shield → no install" is written as an absolute, and a Partner who believes a flagged result is wrong can re-attempt the import after fixing the upstream source, the same recourse a flagged native skill's author already has.

**Service placement, and why it splits across two services.** Skill CRUD + the workspace encryption key store are `services/registry`'s domain (ADR-0062) — the fetch, skillspec validation, and the quarantined `skills` + `skill_external_imports` insert all happen there, in the same package that already does S8's copy-on-approve encrypt/insert. The security scan fan-out (`securityScanStore`, River jobs, `FinalizeScan`) is exclusively `services/gateway`'s — registry has no River client and no path to enqueue a gateway-owned job today, and this ADR does not introduce one. So: **registry's import handler inserts the quarantined row and returns its id; `services/web` (which already calls both services for other multi-step flows, e.g. the Gold panel) immediately follows up with the existing `POST /v1/skills/{id}/security/runs` call against gateway to start the scan** — a two-hop caller-side sequence, not a new service-to-service dependency. The promote/reject step, symmetrically, is a small addition to gateway's existing `FinalizeScan` (`skill_security_store.go`): when the scan's skill has `import_status = 'scanning'`, `FinalizeScan` also writes the `active`/`rejected` outcome directly to that row's `import_status` column (and deletes the row on `rejected`) in the same transaction — consistent with the precedent gateway already sets by reading/writing other `skills` columns it doesn't conceptually "own" (`evals_json`, `body_encrypted`, now `content_hash`/`model_pinned` on `skill_evals`) wherever the two services share one Postgres schema.

This reuses the shield's existing scan pipeline byte-for-byte (same store, same worker, same adapter) — the only new code is the `import_status` gate and the promote/reject hook on scan completion.

### 4. Source tracking — one row per import, provenance only

```sql
CREATE TABLE skill_external_imports (
  skill_id           UUID PRIMARY KEY REFERENCES skills(id) ON DELETE CASCADE,
  source_url         TEXT NOT NULL,
  source_ref         TEXT NOT NULL DEFAULT '',  -- what the importer typed; '' = remote HEAD
  resolved_commit    TEXT NOT NULL,             -- git rev-parse HEAD at fetch time — the actual version graded
  skill_path         TEXT NOT NULL DEFAULT '',  -- in-repo path to SKILL.md's directory; '' = repo root
  imported_by        UUID NOT NULL REFERENCES partners(id) ON DELETE CASCADE,
  imported_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

`skill_id` is the primary key (one import record per skill, 1:1) rather than a join table — an imported skill has exactly one origin, and this is provenance metadata for display ("imported from `<source_url>` @ `<resolved_commit>`"), never a foreign key the runtime resolves through, exactly matching ADR-0147's `imported_from_skill_id` precedent. No polling, no webhook, no update-check in this slice — `resolved_commit` is a frozen fact about slice 1's import, not a live pointer. Detecting that the upstream has since moved past `resolved_commit` is slice 2's job (issue #407 item 2), not built here.

### 5. Explicitly not in this slice

- **Update detection** (#407 item 2) — no polling, no webhook, no "new version available" surface. `resolved_commit` is written once, at import, and never re-checked.
- **Re-scan on update** (#407 item 3) — has no meaning without slice 2's update detection existing first.
- **Foreign eval-suite translation** (#407 item 4) — an imported skill's `evals_json` is empty (Ungraded beyond Bronze) unless the importing Partner authors evals for it themselves through the normal Silver flow; a source repo's own eval format (if any) is not read or translated in this slice.
- **Script execution** — scripts in an imported skill are stored and included in the static skillspec/shield scan like any other skill's, per ADR-0133 §4's existing stance; nothing executes them platform-side, now or per this ADR. The D1 sandbox design remains the blocker for that, unchanged.

## Consequences

**Positive**
- The two gates that matter (skillspec conformance, security shield) are reused byte-for-byte from Bronze/S6 — no new grading or scanning logic, only a new fetch step in front of them and a quarantine state around them.
- Generic git fetch (not a GitHub-specific integration) means the same code path covers every git host from day one, matching the concrete requirement (arbitrary GitHub-compatible and non-GitHub instances) without a provider-specific plugin architecture that would need one adapter per host.
- The hard automated reject-and-delete path (no override) keeps slice 1's trust story simple and matches ADR-0133's literal language — nothing to relitigate later about who can override a shield gate.

**Costs / deferred**
- No update propagation in this slice (deferred to slice 2): an imported skill is frozen at the commit it was fetched at, the same "frozen copy" cost ADR-0147 accepted for internal marketplace installs.
- No override on a rejected import — a Partner whose legitimate skill trips a false-positive shield finding has no recourse in this slice beyond re-attempting after changing the upstream source. Acceptable for a first slice; worth revisiting if false positives prove common once the shield scanner (ADR-0145) has real-world imported-content mileage.
- Adds a new third-party dependency (go-git) to the gateway module — the first time this service clones a git repository itself, versus riding `services/registry`'s existing git-server (inbound, ADR-0062) role. Worth a go.mod/license check, but no runtime-image change needed since go-git is pure Go and the gateway's distroless posture is preserved.

## §6 — Amendment (0.6-closeout H3, issue #425): honesty, not monitoring

Slice 1 shipped the mechanics but left the Partner-facing story incomplete in
three ways this amendment closes, all **within v0.6's honesty scope** — none
of it is the still-deferred slice 2 (upstream-change detection/polling,
#407 item 2), which remains explicitly out of scope and unbuilt.

### 6.1 Loud provenance everywhere, including the skill's own detail view

§4 already wrote provenance to `skill_external_imports` for display, but the
only place it was ever actually shown was the *marketplace browse card*
(ADR-0161 §1, added independently for #421) — never the skill's own detail
view, which is what the importing Partner themselves actually looks at.
`GET /v1/skills/{id}` now includes an `import` object (`source_url`,
`source_ref`, `resolved_commit` + a pre-truncated
`resolved_commit_short`, `skill_path`, `imported_at`) whenever
`skill_external_imports` has a row, and the web editor renders it as a
persistent panel carrying the same explicit warning the import form and the
CLI now also print: **"not monitored for upstream changes — this is a
frozen, point-in-time snapshot."** This reuses ADR-0161's
`imported from <source_url> @ <short-sha> (fetched <date>)` wording rather
than inventing a second phrasing for the same fact.

### 6.2 Re-import — a manual, Partner-triggered re-fetch

`POST /v1/workspaces/{slug}/skills/{id}/reimport` (registry) re-fetches from
the skill's recorded `source_url`, re-resolving `source_ref` (blank
re-resolves whatever ref is on record — a branch name naturally picks up
the latest commit) and re-running the exact same static-conformance gate
§2 already gates a fresh import on. A static failure touches nothing — the
skill's current content stays exactly as it was. A static pass **overwrites**
the skill's content in place, updates `skill_external_imports` (upsert on
`skill_id`, since a skill has one current origin, not a history of them),
and re-quarantines it (`import_status` back to `'scanning'`) for a fresh
shield scan — `services/web` follows up with the same
`POST /v1/skills/{id}/security/runs` two-hop §3 already established.

This is a deliberate **replace semantics**, not a safety net: if the newly
re-fetched content then fails the shield, the skill ends up `'rejected'`
even though a working version existed a moment before the re-import was
triggered. There is no shadow "last known good" copy kept to silently fall
back to — that would itself be a dishonest UX (silently serving stale
content while claiming the re-import "worked"). The recourse is identical to
a fresh rejected import: fix the upstream source, re-import again. This is
still distinct from slice 2's deferred scope: re-import is Partner-initiated
on demand, never automatic, and there is still no signal that a re-import
is *available* (no "N commits behind" badge) — only that it can be asked
for.

The CLI gets equivalent verbs: `collective plugin skill import` and
`collective plugin skill reimport`, both printing the same no-monitoring
note the web UI shows, so CLI-only workflows aren't a second-class citizen
of this honesty pass.

### 6.3 Rejection keeps the row and names the finding

§3's original design deleted a `'scanning'` skill outright on a
flagged/inconclusive scan. `'rejected'` was already a valid `import_status`
CHECK-constraint value from the original migration but was never actually
written — the row was gone before it could reach that state. That silent
deletion is the amendment's core honesty gap: a Partner whose import got
rejected saw the skill simply vanish, with no record anywhere of what
tripped the shield.

Gateway's `resolveImportQuarantine` (in `FinalizeScan`) now writes
`import_status = 'rejected'` instead of deleting on flagged/inconclusive.
The row, its `skill_external_imports` provenance, and its
`skill_security_scans`/`skill_security_scan_results` rows are all kept.
`'rejected'` needs **no new surface-exclusion code**: every attach/list/
marketplace query already allowlists `import_status IN ('native', 'active')`
explicitly (not a blacklist of `'scanning'`), so `'rejected'` falls out of
every one of those surfaces exactly the way `'scanning'` always did.
Registry's `GetRejectionFindings` reads the rejecting scan's
`skill_security_scan_results` and flattens every adapter's findings
(`adapter`, `message`, `severity`) onto `GET /v1/skills/{id}` as
`rejection_findings` — the skill's own editor page renders these as a named,
itemized list, never a bare "rejected."

No override is added — ADR-0133's "no clean shield → no install" stays
absolute. The only way out of `'rejected'` is a re-import (§6.2) of upstream
content that passes.

### 6.4 Consequences of this amendment

**Positive**
- Closes the "the skill just disappeared" gap without touching the shield's
  own trust model — still zero manual override, still fail-closed.
- `'rejected'` reuses `import_status`'s existing allowlist convention with no
  new exclusion logic to get wrong or drift out of sync with the others.
- Re-import reuses every existing seam byte-for-byte (fetch, static gate,
  encrypt, quarantine, scan-trigger) — the only new code is the provenance
  upsert and the "overwrite in place" step.

**Costs / deferred**
- A rejected skill's row now persists indefinitely with no automatic
  cleanup — acceptable at this scale (it's invisible everywhere but the
  owner's own view of it), but worth a retention pass if rejected-import
  volume ever becomes real.
- A re-import that fails the shield destroys the previously-working
  version's usability (marked `'rejected'` too) — an accepted, documented
  tradeoff (§6.2), not an oversight, but real: a Partner who re-imports
  casually can turn a working skill unusable if upstream has since
  regressed.
- Upstream-change *detection* (knowing a re-import is available/desirable
  before being asked) remains completely unbuilt — slice 2, #407 item 2.
