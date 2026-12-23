# ADR-0147 — Internal marketplace: copy-on-approve install

**Status:** Accepted
**Implementation:** Implemented (PR #409, S8).
**Date:** 2026-07-01
**Builds on:** ADR-0133 (Skills IDE — names v1 as the internal marketplace, the app-store-shaped
browse → grade+shield+permission-card → install arc), ADR-0062 (per-workspace-encrypted skill
bodies — the crypto boundary a copy must cross), ADR-0109 (agent ownership-transfer nomination —
the offer/approve shape this reuses at skill grain), ADR-0145 (security shield — the gate an
imported skill's own axis, surfaced but not yet re-derived on copy).
**Relates:** #349 (S8), #341 (Skills IDE epic), #407 (S8b — external import/lifecycle, explicitly
out of scope here).

---

## Context

ADR-0133 §4 named the v1 marketplace shape (browse another Partner's listed skills, see grade +
shield + a plain-English permission card, install) but left two mechanics as slice-level decisions:
what "install" actually does to the skill, and who authorizes it. Both needed settling before any
code could be written, since they shape the schema, the ACL gate, and the copy step itself.

## Decision

**1. Install copies the skill; it is never a live reference or an ownership transfer.** Approving a
request inserts a new, independently-owned `skills` row in the requester's workspace — same
frontmatter and body, re-encrypted under the *destination* workspace's AES-256-GCM key (ADR-0062)
after being decrypted under the *source* workspace's key. The source skill and its owner are
unaffected; the copy has no ongoing link back (`imported_from_skill_id` is provenance metadata for
display — "installed from X" — never a foreign key the runtime resolves through). This was chosen
over a live-reference model (the copy always runs the owner's current version) because a reference
would mean the shield/grade shown at install time is no longer the version actually running, and
because ADR-0062's crypto boundary is per-workspace by design — a live cross-workspace reference
would need its own new ACL-and-decrypt path rather than reusing the existing skill-CRUD one. It was
chosen over an ADR-0109-style ownership transfer because transfer moves a single skill between one
owner and another; a marketplace install is *sharing* — the same skill legitimately lives, edited
independently, in many Partners' workspaces at once.

**2. Install requires the source owner's approval — self-service was considered and rejected.**
`skill_install_requests` follows the exact two-party shape ADR-0109 established for agent
nominations (`pending → approved/declined`, a partial unique index preventing duplicate concurrent
requests): the requester files a request naming which of their own plugins to install into; only the
skill's owner (via the same `skill:write`-on-workspace gate that already governs editing it) may
approve or decline. This trades the frictionless app-store feel ADR-0133 sketched for consistency
with how every other cross-Partner grant in this system works (agent nomination, review-thread
open, consultancy intent) — none of them are self-service, and a skill an owner shares is still
their authored work circulating under their name.

**3. `permissionCard()` states in plain English what a skill can do.** It is built from the shield
status, the `allowed-tools` frontmatter, script and network-access detection, and import provenance
(`skill_marketplace_logic.go`).

**4. A copy's grade is a snapshotted "as of import" badge, not a live-updating one.** `SetSkillImportProvenance`
stamps `imported_grade` once, at copy time, from the source's grade *at that moment*
(`SkillGrade` — best-effort; a read miss leaves it blank rather than blocking the install). The copy
then re-earns its own grade going forward exactly like any other skill — running Bronze/Silver/Gold
against it is unaffected by this column. This is a provisional default.

## Consequences

**Positive**
- Copy-on-approve sidesteps live cross-workspace coupling entirely — no new "who can read a skill
  they don't own" ACL surface, no stale-shield-on-a-moving-target risk. The trust story stays simple:
  what you installed is what the house had graded at that moment, full stop.
- Reusing the ADR-0109 offer/approve shape means the review-queue UX, the partial-unique-pending
  index, and the "only the owner decides" gate are all precedent, not novel design.

**Costs / deferred**
- No update propagation: if the source skill improves, every installed copy is frozen at
  install-time content until re-requested. Acceptable for v1 (ADR-0133 sidesteps "arbitrary
  untrusted code" by keeping trust house-computed; a stale-but-once-trusted copy is a materially
  smaller risk than a live one) — but it means "17 Partners installed my skill" and "I fixed a bug in
  it" are two facts with no bridge between them today. #407 (S8b) is where update-tracking belongs,
  for *external* sources; whether internal marketplace copies ever get an update-notify path is an
  open question this ADR does not answer.
- `imported_grade` can go stale immediately (the source re-grades a minute later) — it is
  documentation of provenance, not a live trust signal. A UI that reads it as "this is still true"
  would be wrong; the browse page's live grade lookup (queried fresh per browse) is the actual
  signal, this column is only ever shown on the copy's own page as history.
