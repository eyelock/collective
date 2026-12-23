# ADR-0186: Immutable skill versions — a live pointer, a draft beside it, and a plaintext content identity

**Status:** Proposed
**Implementation:** Not started — design-only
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

`skills` keeps name, workspace, listing/import metadata, and gains `live_version_id` (NOT NULL) and `draft_version_id` (nullable). The editor writes to a **mutable working copy**; any act that produces evidence — Run Bronze/Silver, a security scan, enabling shadow (ADR-0187), "Save version" — first **snapshots the working copy into a new immutable version** and attaches the evidence to it. Evidence can therefore never reference content that later changes.

### 3. Plaintext content identity

`ContentHash` is redefined over the **canonicalised plaintext** body + frontmatter + `evals_json`. The same content yields the same hash in every workspace, which is what makes evidence portable (ADR-0159 §2, ADR-0187 §4). The hash is server-internal: it is never returned on a cross-tenant surface, so it cannot be used to confirm a guess about another workspace's private skill.

### 4. Switching live is explicit, logged and reversible

Moving `live_version_id` is a deliberate action by the skill owner (collective admin for collective-owned skills). The Concierge may *suggest* it with a comparison — "v4 matches v3 on 120 shadow cases at 30% lower cost; switch?" — but never performs it, following ADR-0159 §4's "suggest, never silently switch". Each switch is recorded in the ADR-0074 transition shape `{at, from → to, actor_kind, actor_id, reason}`. **Rollback is the same act pointed at any earlier version.**

### 5. Evidence attaches to a version

`skill_evals`, `skill_security_scans` and Gold targets gain `skill_version_id`. A skill's displayed grade is its **live** version's grade; the editor shows the draft's own grade beside it. ADR-0148 staleness becomes "the live version changed", not "the row changed".

### 6. The git endpoint serves real history

Each version is a commit whose parent is `parent_version_id`'s commit; `live` is a ref. YNH bundles fetch the live ref. Versioning `plugins.version` from this history is deferred and has no consumer yet.

### 7. Copy and import preserve versions

Marketplace install copies the **source's live version** (same plaintext → same `content_hash`) and records `imported_from_version_id`. External imports map each resolved upstream commit to a version, so ADR-0181 update detection becomes "a new upstream commit ⇒ a new draft version" rather than an in-place overwrite.

### 8. Migration

One version per existing skill (`seq = 1`, `live_version_id` set), hashes recomputed over plaintext; existing eval and scan rows are linked to that version when their old ciphertext hash matches the current row, and left unlinked (and therefore stale) otherwise.

## Surfaces — the definition of done

Each must read or write through the version model before this ships: skill editor (working copy, version list, switch/rollback), Bronze/Silver/Gold runners, grade + shield rollups, security scanner fan-out, runtime injection (ADR-0138 — **live only**), routing derivation (ADR-0159 / PR #533 derives from `skill_evals`), marketplace install and capability card, external import + drift, git endpoint / YNH bundles, `seed_fixtures.go` and the demo seed, the CLI skill commands.

## Tripwires

- A test that the runtime-injection path reads `live_version_id` and nothing else — a draft can never reach a real interaction.
- A test that every `skill_evals` / `skill_security_scans` row created after migration has a non-null `skill_version_id`.
- A test that the same plaintext installed into two workspaces yields equal `content_hash`.

## Consequences

- Editing becomes free: the live version keeps serving, and keeps its grade and (ADR-0187) its tier, while a draft earns evidence.
- Storage grows with each saved version. Versions are small, encrypted text; no pruning until volume shows a need (and pruning must never remove a version that is live, the parent of live, or referenced by evidence).
- `ContentHash` changes meaning — every existing hash is recomputed in the migration, and ADR-0148's staleness comparison must move in the same PR.

## Rejected alternatives

- **Keep the mutable row; drop tier/grade on every edit.** Simple, but it punishes iteration, makes rollback impossible, and leaves evidence permanently orphaned.
- **Real git repositories per workspace as the store.** Gives history for free but splits the source of truth from Postgres, breaks encryption-at-rest (ADR-0062 / NFR6) and tenant scoping. The endpoint *presents* history; Postgres remains the store.
- **Version only on publish/listing.** Leaves eval evidence on unversioned content — exactly the gap this ADR closes.
