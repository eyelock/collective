# Tutorial 66 — External skill import: honesty + re-import

**E2E:** `tests/e2e/66-skill-import-provenance.sh`
**ADR:** [0152](../architecture/adr/0152-external-skill-import-git-source.md) (git-source import + this honesty amendment), builds on [0145](../architecture/adr/0145-security-shield-scanner-adapters.md) (the shield scan this reuses unmodified), [0156](../architecture/adr/0156-bronze-smoke-run-eval-engine.md) (the static-conformance gate), relates to [0161](../architecture/adr/0161-marketplace-capability-card-fail-closed.md) (the marketplace browse card's provenance line, reused here)
**PRD:** issue #425 (0.6-closeout H3)

---

Skills list with marketplace, install requests, import and new skill buttons.

![Skills list with marketplace, install requests, import and new skill buttons](images/external-skill-import-skills.png)

## What this covers

Import a skill from git form with the not-monitored notice.

![Import a skill from git form with the not-monitored notice](images/external-skill-import-import.png)

The source is an `http` or `https` git URL. Other forms (`file://`, `ssh://`,
`git://`, `user@host:path`, a local path) and addresses on an internal network
are refused with one message. An installation with its own internal git server
lists it in [`OUTBOUND_ALLOWED_HOSTS`](../runbooks/lifecycle/secrets-setup.md).

ADR-0152 lets a Partner import a skill from a git remote: fetch → validate
→ quarantine → security-shield scan → promote-or-reject. Slice 1 shipped that
path but left two honesty gaps and no way back in:

1. **No loud signal that an import is a frozen snapshot.** Nothing told the
   importing Partner, at import time or when looking at the skill later, that
   the platform does not watch the upstream repo for later changes —
   including the worst case, that the version they run was found compromised
   upstream after the fact.
2. **No re-import.** The only way to pick up upstream's later state was to
   import a brand-new skill from scratch.
3. **A rejected import vanished with no reason.** If the security shield
   flagged or couldn't complete on an imported skill, slice 1 deleted the row
   outright — the skill (and why it failed) was simply gone.

This is v0.6 scope for **honesty**, not monitoring: there is still no
polling, no webhook, no "new version available" badge. Automatic
upstream-change detection remains slice 2 (issue #407 item 2), not built
here. What changed is that every surface now tells the truth about what it
knows, and a Partner can act on that truth by re-fetching on demand.

---

## Loud provenance, everywhere

Every surface that shows an imported skill now carries the same three facts
— source URL, resolved commit, fetch date — plus an explicit warning:

- **Import time** (web form, CLI): a "not monitored for upstream changes"
  notice before and after the fetch.
- **The skill's own detail view** (not just the marketplace browse card,
  which ADR-0161 already covers): a persistent panel with the source, ref,
  resolved commit, fetch date, and the same warning, plus a **Re-import
  latest** action.
- **`GET /v1/skills/{id}`**: an `import` object (`source_url`, `source_ref`,
  `resolved_commit`, `resolved_commit_short`, `skill_path`, `imported_at`)
  whenever the skill has one, `import_status`, and — only once a rejection
  has happened — `rejection_findings`.
- **The CLI** (`collective plugin skill import` / `reimport`): prints the
  same no-monitoring note alongside the raw JSON response.

## Re-import

```
POST /v1/workspaces/{slug}/skills/{id}/reimport
{"source_ref": ""}   # optional override; blank re-resolves the recorded ref
```

Re-import re-fetches from the skill's recorded source (a branch ref
naturally picks up the latest commit; a pinned tag/SHA re-fetches the
identical content, which is still a legitimate way to re-run today's shield
rules against it), re-validates statically, and — only if that passes —
**overwrites the skill's stored content in place** and re-quarantines it
(`import_status` back to `'scanning'`) for a fresh security scan. Provenance
(`skill_external_imports`) is updated to the new commit/ref/fetch time; a
skill has exactly one current origin, not a history of them.

This is a deliberate **replace**, not a new skill: if the re-fetched content
fails the shield, the skill ends up `'rejected'` even though a working
version existed a moment ago. There is no "last known good" shadow copy to
silently fall back to — that would be its own kind of dishonesty. The
recourse is the same one a fresh rejected import already has: fix the
upstream source and re-import again.

A static-validation failure (missing frontmatter field, bad YAML, etc.)
touches nothing — the skill's current content is untouched until the new
fetch is known-good, and the response names the failing field
(`findings: [{field, message, severity}, ...]`), the same shape every
skillspec rejection in this platform already uses.

## Rejection now names the failing finding — and doesn't delete the skill

Previously, a shield-rejected import (flagged or inconclusive) was deleted
outright. `import_status = 'rejected'` was already a valid value in the
schema's own CHECK constraint but was never written — the row was gone
before it could be. Now:

- The row, its `skill_external_imports` provenance, and its
  `skill_security_scans`/`skill_security_scan_results` rows are **kept**.
- `import_status` flips to `'rejected'` — excluded from every
  attach/list/marketplace surface by the exact same
  `import_status IN ('native', 'active')` allowlist `'scanning'` already
  relied on. No new surface code was needed.
- `GET /v1/skills/{id}` returns `rejection_findings`, flattened from every
  adapter's findings on the scan that rejected it (`adapter`, `message`,
  `severity`) — the skill's own detail view renders these as a destructive
  alert, never a bare "rejected."
- There is still **no manual override**. The only way out of `'rejected'` is
  a re-import of upstream content that passes — same absolute
  "no clean shield → no install" stance ADR-0152 already set.

## What this deliberately does not do

- **No upstream-change monitoring.** No polling, no webhook, no "new version
  available" surface — slice 2 (#407 item 2), not built here. Re-import is a
  manual, Partner-triggered action, not automatic.
- **No rollback to a prior good version on a failed re-import.** Covered
  above — an intentional honesty choice, not an oversight.
- **No foreign eval-suite translation.** Unchanged from ADR-0152 §5 — still
  out of scope.

## How it's tested

`tests/e2e/66-skill-import-provenance.sh` drives the whole flow live against a
running stack, using a local git fixture repo (no network): import → real
security-scan → promote-to-`active`, then advances the fixture a commit and
re-imports → re-scan → re-promote. The static-gate rejection (bad frontmatter
on re-import) and the "re-import a never-imported skill" error are both
exercised end-to-end and asserted to **name their reason**.

The **shield-rejection** surface (`import_status='rejected'` + named
`rejection_findings`) is verified deterministically: the chapter simulates
the exact terminal state gateway's
`resolveImportQuarantine` writes on a flagged scan — the scan + finding rows
kept, `import_status='rejected'` — via direct SQL (E2E owns SQL, ADR-0036),
then asserts the registry read-path names the finding + adapter and excludes
the skill from the list surface. The gateway's own reject-not-delete write is
a small `UPDATE`-vs-`DELETE` change in `FinalizeScan`.
