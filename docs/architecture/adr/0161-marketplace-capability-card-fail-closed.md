# ADR-0161 — Marketplace permission card: real capability derivation, fail-closed on scan gaps, and confirming the imported-grade snapshot

**Status:** Accepted
**Implementation:** Implemented (0.6-closeout B1, issue #421)
**Date:** 2026-07-04
**Builds on:** ADR-0147 (internal marketplace copy-on-approve — names the `permissionCard()` gap at §3 and flags the imported-grade snapshot as an unconfirmed implementer default at §4), ADR-0145 (security shield scanner-adapter fan-out — the `skill_security_scans`/`skill_security_scan_results` state this card now reads fail-closed), ADR-0152 (external skill import — the `skill_external_imports` provenance this card now surfaces)
**Relates:** #421 (0.6-closeout B1, v0.6 release blocker), #349 (S8 marketplace), #407 (S8b external import)

---

## Context

Under ADR-0147 §3 as first built, `permissionCard()` derived bullets only from `allowed-tools` frontmatter, so a script-bearing skill's marketplace listing understates what it can do, against the platform's own stated value proposition that the shield exists for *informed consent*. Separately, ADR-0147 §4 snapshotted an installed copy's `imported_grade` at copy time and left that decision open for confirmation. Issue #421 (v0.6 release blocker) asks for both: close the capability-derivation gap with real signals, render fail-closed when the shield hasn't finished, and settle the snapshot question one way or the other.

Three things about this codebase's actual skill model shaped the fix:

1. **A skill is one encrypted file, not a bundle.** There is no `scripts/`, `references/`, or `assets/` directory stored anywhere in the schema (`skills.body_encrypted` is the entire authored content) — despite ADR-0133/0145's aspirational language about "bundled scripts," the only place a script can live today is a fenced code block inside the skill's own Markdown body. "Detect bundled scripts" therefore means "detect an executable-language fenced code block in the decrypted body," not parsing a file tree that doesn't exist.
2. **The body is encrypted, and the browse list previously never decrypted it.** `ListMarketplaceSkills` read only `frontmatter` (plaintext JSONB) plus a per-row `SkillGrade` lookup. Deriving a body-content signal means decrypting each listed skill's body during browse — the same best-effort-per-row cost profile the existing `SkillGrade` lookup already accepts (a lookup miss just means no chip; a decrypt miss here just means no body-derived signal, never a browse failure).
3. **Shield status was already looked up live, per browse, per row** (`skill_security_scans`, ordered by `created_at DESC LIMIT 1`) — so the marketplace's *own* rendering was never at risk of reading a stale snapshot. The only place a snapshot exists at all is `skills.imported_grade`, written once by `SetSkillImportProvenance` at copy time and never touched again, and it is displayed only on the installed copy's own page (`skill_editor.html`), never fed into the browse listing or the permission card.

## Decision

**1. `permissionCard()` derives from three real signals, not one declared one.** `services/registry/skill_marketplace_logic.go`'s `permissionCard(frontmatter, body, shieldStatus, imported *importProvenance) []string` now combines:

- `allowed-tools` frontmatter (unchanged, still the most reliable single signal).
- **Body-derived script detection** — a fenced code block tagged with an executable interpreter (`bash`, `sh`, `python`, `ruby`, `node`, `powershell`, etc. — see `scriptFencePattern`) adds "runs bundled scripts (shell/code) as part of its instructions". This is the concrete fix for ADR-0147 §3: a skill with *no* `allowed-tools` declared at all, but a body that tells an agent to run `rm -rf` in a bash fence, is no longer invisible.
- **Network-access detection**, from two independent sub-signals: a network-shaped `allowed-tools` entry (`WebFetch`, `WebSearch`, or a `Bash(curl:*)`-style scoped grant) OR the body itself naming a network call (`curl`, `wget`, `fetch(`, `requests.get/post`, `axios.`, `urllib`, `http.get/post`).
- **Import provenance** (ADR-0152), when the listed skill is itself a promoted external import: "imported from `<source_url>` @ `<short-sha>` (fetched `<date>`)" — the same "installed from X" display precedent ADR-0147 set for `imported_from_skill_id`, now surfaced on the browse card too.

**2. Fail-closed rendering is the card's first concern, not an afterthought.** `shieldStatusLines(status)` is evaluated before anything else and prepended to the card:

| Shield status | Card line |
|---|---|
| `clean` | (none — a clean scan adds no caveat) |
| `flagged`, `inconclusive` | "security scan flagged this skill — review the findings before installing" |
| `""`, `queued`, `running` | "capabilities not fully verified — security scan has not completed" |

An unscanned skill and a clean one must never render identically. The previous behavior — an empty `permission_card` rendered by the web template as the plain, unstyled "no declared tool permissions" — read as confirmation of safety for a skill nobody had actually looked at. `handleBrowseMarketplace` also now emits a `capabilities_verified` boolean (`true` iff `shield_status == "clean"`) so `marketplace_browse.html` can render a distinct `alert-warning` box above the bullet list whenever verification is incomplete, rather than relying on a Partner reading prose carefully.

**3. The imported-grade snapshot is confirmed, not changed — and the confirmation comes with an explicit non-goal.** ADR-0147 §4's snapshot-at-copy-time design (`imported_grade` written once by `SetSkillImportProvenance`, never re-derived, displayed only as historical provenance on the copy's own page) is **accepted as final**, for the reason ADR-0147 already gave and this ADR now formally signs off on: a live-re-derived "grade of the version I actually copied" is not a coherent question once the copy has re-earned its own separate grading history — the source skill's *current* grade describes the source, not the copy sitting in a different Partner's workspace. Re-querying it live would blur "what the house said about this content when you got it" into "what the house currently says about a different skill you don't own," which is a worse trust story, not a better one.

  The explicit non-goal this ADR adds: **`imported_grade` (and any future per-skill snapshot column like it) must never be read by the marketplace browse/permission-card path.** That path already does the right thing today (`Grade` and `ShieldStatus` are both queried fresh, per row, per browse) — this ADR makes that invariant a documented rule, not an accident of the current query shape, so a future optimization pass doesn't "simplify" browse by reading a cached/snapshotted column instead. Anywhere a snapshot is shown, it must be visually and textually distinguishable from a live signal (ADR-0147 §4 already requires this on the copy's own page: "this column is only ever shown on the copy's own page as history").

**4. `permissionCard()`'s new body-scan is bounded to what a scan already implies is safe to read.** Decrypting a listed skill's body during browse uses the exact same `skills.Decrypt`/`KeyStore` seam `copyInstalledSkill` already uses for the actual install copy — no new crypto path. A decrypt failure is best-effort (falls back to the allowed-tools-only signal for that row), matching the existing `SkillGrade` best-effort convention, so a key-store hiccup degrades one row's card, not the whole browse response.

## Consequences

**Positive**
- Closes the capability-derivation gap in the original ADR-0147 §3 card: a script-bearing skill with no declared `allowed-tools` is no longer indistinguishable from a plain-text skill on its marketplace listing.
- The shield's fail-closed posture (ADR-0145 §5: "an adapter that errors is treated as inconclusive, not clean") now has a symmetric fail-closed posture on the *display* side — an unscanned or inconclusive skill states its own uncertainty, closing the gap between "the shield fails closed internally" and "the UI reads as safe regardless."
- Settles ADR-0147 §4's open confirmation request without re-litigating the copy semantics — the design is unchanged, only formally accepted, with the marketplace-read-freshness invariant made explicit so it survives future refactors.

**Costs / deferred**
- Per-row body decryption on every marketplace browse is new work the browse endpoint didn't do before (N decrypts where N = listed skills a Partner can see). Acceptable at today's scale (the same "N per-row lookups in a loop" pattern `SkillGrade` already established); worth revisiting if marketplace listings grow large enough for this to show up in latency.
- The script/network detection is a regex heuristic over Markdown body text, not a parse of what an agent runtime would actually execute — it can both under- and over-report (a fenced `bash` block that's example output, not an instruction, still trips the "runs bundled scripts" line). This is deliberately conservative in the safe direction: a false positive costs a Partner an extra read of a harmless bullet; a false negative is the exact silent-understatement risk this ADR exists to close. The security shield's own scanner-adapter findings remain the authoritative signal; this heuristic is a best-effort supplement for the (not uncommon) case where no scan has run yet.
- No change to `skill_external_imports`/`imported_grade` schema or write path — this ADR is a read-path and confirmation change only.
