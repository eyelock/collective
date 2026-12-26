# ADR-0186: Immutable skill versions — a live pointer, a draft beside it, and a plaintext content identity

**Status:** Proposed
**Implementation:** In progress — slices 1–6 (version table, live pointer, plaintext `ContentHash`, runtime + git endpoint read live only, evidence attributed to versions; editor drafts: saves edit the working copy, Bronze/Silver/scans freeze it as a draft, `skill:publish` makes a version live or rolls back, logged in `skill_version_transitions`; marketplace install copies the source's live version with its evals — same `content_hash` — and records `imported_from_version_id`; re-import of an active skill, and promotion of a clean drift candidate, write a draft that needs a clean scan of its own to go live; Gold enrollment needs Silver on live's own content). §6's git history is not built here: it needs agents and plugin metadata versioned too, so it moves to plugin versioning (a follow-on ADR), which replaces per-skill make-live with plugin publish
**Date:** 2026-10-27
**Builds on:** ADR-0062 (skills as the unit of expertise; the workspace git endpoint), ADR-0133 / 0140 / 0146 / 0156 (medallion evals that need a stable thing to grade), ADR-0148 (grade/shield staleness via `content_hash`), ADR-0147 (marketplace copy-on-approve), ADR-0152 / 0181 (external import + upstream drift), ADR-0159 (routing proofs keyed on skill content)
**Enables:** ADR-0187 (per-skill autonomy ladder — tiers attach to a version, not a mutable row)

---

## Context

A skill today is **one mutable row**: `skills (workspace_id, name)` holds `body_encrypted`, `frontmatter` and `evals_json`, and an edit overwrites them in place. Three consequences follow:

1. **Evidence is orphaned by every edit.** `skill_evals` and `skill_security_scans` stamp a `content_hash` so ADR-0148 can flag them stale — but the content they proved is gone. There is no way to keep running the proven text while a revision is tested, and no way to roll back.
2. **The content identity is not portable.** `libs/skills.ContentHash(bodyEncrypted, evalsJSON)` hashes the **ciphertext**. A marketplace install (ADR-0147) re-encrypts under the installing workspace's key, so byte-identical content gets a different hash. Any evidence meant to travel with a skill — ADR-0159's routing proofs, ADR-0187's autonomy evidence — cannot be matched across workspaces.
3. **The git endpoint has no history.** `services/registry/githttp_objects.go` synthesises a single parentless commit (`commitData`) from the current row on every fetch. It looks like git to YNH, but there is nothing behind it. `plugins.version` is a free-text `0.1.0` that nothing derives.

Imported skills are the one place versions already exist (`resolved_commit` / `drift_commit`), but those point at an upstream repo, not at anything the platform keeps.

## Decision

**A skill becomes an identity with immutable versions. Agents run the *live* version; a *draft* is developed and proven beside it; switching live is always an explicit, owner-approved act. Content identity is computed over plaintext.**

### 1. `skill_versions` — append-only

Each version holds `body_encrypted`, `body_iv`, `frontmatter`, `evals_json`, a per-skill monotonic `seq`, `parent_version_id`, `content_hash`, `created_by`, `created_at` and an optional note. Rows are never updated; there is no code path that writes to an existing version (enforced by the repository seam, ADR-0030, and a test asserting no `UPDATE skill_versions` exists).

### 2. The `skills` row becomes identity + pointers

`skills` keeps name, workspace, listing/import metadata, and gains `live_version_id` (NOT NULL), `draft_version_id` (nullable) and `live_name`, the live version's name. Agents and bundles know a skill by that name, so it is unique in a workspace, as the working copy's name already is: a create, rename or make-live that would give two skills one name is refused (409). The editor writes to a **mutable working copy**; any act that produces evidence — Run Bronze/Silver, a security scan, enabling shadow (ADR-0187), "Save version" — first **snapshots the working copy into a new immutable version** and attaches the evidence to it. Evidence can therefore never reference content that later changes.

### 3. Plaintext content identity

`ContentHash` is redefined over the **canonicalised plaintext** body + frontmatter + `evals_json`. The same content yields the same hash in every workspace, which is what makes evidence portable (ADR-0159 §2, ADR-0187 §4). The hash is server-internal: it is never returned on a cross-tenant surface, so it cannot be used to confirm a guess about another workspace's private skill.

### 4. Switching live is explicit, logged and reversible

Moving `live_version_id` is a deliberate action by the skill owner (collective admin for collective-owned skills). The Concierge may *suggest* it with a comparison — "v4 matches v3 on 120 shadow cases at 30% lower cost; switch?" — but never performs it, following ADR-0159 §4's "suggest, never silently switch". Each switch is recorded in the ADR-0074 transition shape `{at, from → to, actor_kind, actor_id, reason}`. **Rollback is the same act pointed at any earlier version.**

### 5. Evidence attaches to a version

`skill_evals` and `skill_security_scans` gain `skill_version_id`: the latest version of the skill whose `content_hash` equals the hash the row records, so attribution always agrees with the hash. Gold targets are enrolment config, not evidence; the Gold rows they produce carry the version. A skill's displayed grade is its **live** version's grade; the editor shows the draft's own grade beside it.

*Amended 2026-10-29:* ADR-0148 staleness stays on `content_hash`, not on version id. With §3's plaintext identity, the hash already means "same content", so evidence for content you return to (an edit back, or a rollback) is fresh again, where a version-id comparison would call it stale. The version id is attribution — which version earned this — and the key ADR-0187's tiers attach to. A row is unattributed (NULL) when no version holds its content: a queued Silver run, a drift candidate not yet promoted, or a row written before versions existed.

*Amended 2026-10-30 (slice 3):* Bronze, Silver and security evidence counts only for the content it examined — the live badge never borrows a draft's pass, and a rollback does not inherit the grade of the version it left. ADR-0148's "stale" therefore remains for Silver's model change and for Gold, which monitors whatever is live and is stale between a switch and its next sweep. Switching live needs a new permission, `skill:publish`, held by `workspace.owner` (not `workspace.co_admin`): an editor can change and test a skill, only the owner chooses what agents run. Re-importing from upstream replaces live content, so it needs `skill:publish` too (narrowed by slice 5, §7: only when it still overwrites live).

### 6. The git endpoint serves real history

Each version is a commit whose parent is `parent_version_id`'s commit; `live` is a ref. YNH bundles fetch the live ref. Versioning `plugins.version` from this history is deferred and has no consumer yet.

### 7. Copy and import preserve versions

Marketplace install copies the **source's live version** (same plaintext → same `content_hash`) and records `imported_from_version_id`. External imports map each resolved upstream commit to a version, so ADR-0181 update detection becomes "a new upstream commit ⇒ a new draft version" rather than an in-place overwrite.

*Amended 2026-10-30 (slice 5):* "a new upstream commit ⇒ a new draft version" is taken at re-import, not at detection: the drift sweep keeps staging and shadow-scanning candidates (ADR-0181), and the Partner's re-import turns the candidate — or a fresh fetch — into a draft. Live keeps serving, so an editor (`skill:write`) can re-import; the working copy is replaced, so re-import refuses over unpublished changes unless asked to replace them. An imported skill's version goes live only with a clean, non-shadow scan of its own content, so a promoted candidate counts only when its scan hashed exactly the draft (a skill that keeps its own evals is different content, and is re-fetched and scanned instead). A skill still quarantined or rejected has no live version worth protecting and is overwritten as before, which needs `skill:publish`. A scan moves a quarantined skill to `active` or `rejected` only when it examined the live version's content; a scan of a draft changes nothing, and a quarantined skill whose cleanly scanned draft is made live becomes `active`.

### 8. Migration

One version per existing skill (`seq = 1`, `live_version_id` set), so agents run the same content as before. Its `content_hash` is a placeholder that no real hash can equal: the plaintext hash needs the workspace key, which a SQL migration does not have. Nothing is recomputed or backfilled, and no existing eval or scan row is linked to a version. So after the upgrade:

- grades and shields earned before it read stale until re-run, with no carry-over;
- each existing skill shows unpublished changes until its owner makes it live;
- Gold targets see changed content and run once more;
- an import still quarantined at the upgrade is released by making it live after a clean scan, or by re-importing it.

## Surfaces — the definition of done

Each must read or write through the version model before this ships: skill editor (working copy, version list, switch/rollback), Bronze/Silver/Gold runners, grade + shield rollups, security scanner fan-out, runtime injection (ADR-0138 — **live only**), routing derivation (ADR-0159 / PR #533 derives from `skill_evals`), marketplace install and capability card, external import + drift, git endpoint / YNH bundles, `seed_fixtures.go` and the demo seed, the CLI skill commands.

## Tripwires

- A test that the runtime-injection path reads `live_version_id` and nothing else — a draft can never reach a real interaction.
- A test that every completed, non-shadow `skill_evals` / `skill_security_scans` row with a real content hash names the version holding that content.
- A test that the same plaintext installed into two workspaces yields equal `content_hash`.

## Consequences

- Editing becomes free: the live version keeps serving, and keeps its grade and (ADR-0187) its tier, while a draft earns evidence.
- Storage grows with each saved version. Versions are small, encrypted text; no pruning until volume shows a need (and pruning must never remove a version that is live, the parent of live, or referenced by evidence).
- `ContentHash` changes meaning. Existing hashes are not recomputed (§8), so evidence recorded before the upgrade reads stale, and ADR-0148's staleness comparison moves in the same PR.

## Rejected alternatives

- **Keep the mutable row; drop tier/grade on every edit.** Simple, but it punishes iteration, makes rollback impossible, and leaves evidence permanently orphaned.
- **Real git repositories per workspace as the store.** Gives history for free but splits the source of truth from Postgres, breaks encryption-at-rest (ADR-0062 / NFR6) and tenant scoping. The endpoint *presents* history; Postgres remains the store.
- **Version only on publish/listing.** Leaves eval evidence on unversioned content — exactly the gap this ADR closes.
