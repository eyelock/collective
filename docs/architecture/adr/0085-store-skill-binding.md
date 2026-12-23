# ADR-0085: Store→skill binding — packaging crates carried in the YNH bundle (flat references/)

**Status:** Accepted
**Implementation:** Shipped — the `skill` context kind for `store_bindings`, owner-only
bind/unbind/list, and the export rung that materialises a skill's bound stores' items FLAT
under `skills/<name>/references/`. The agent-level bundle materialisation of ADR-0082 is removed.
**Date:** 2026-06-05
**Builds on:** ADR-0079 (the Store spine — bindings, grains, party-guard), ADR-0082 (grounding —
the binding/export machinery this rung re-homes), ADR-0062 (the plugin/skills model + the
synthetic git bundle — `githttp.go`), ADR-0081 (skill spec conformance — the export gate)
**Supersedes:** ADR-0082 **in part** — the bundle-placement portion only (the `agents/<slug>/references/<store-name>/...` materialisation in its §4). The store→agent binding itself, its double-ownership guard, and its owner-private read all stand (narrowed in meaning, below). 

**Note (2026-12-23):** where this ADR says an agent is `agents/<slug>/agent.md`, the bundle now
writes `agents/<slug>.md`: ynh reads agents only as files directly in `agents/`
([#13](https://github.com/eyelock/collective/issues/13)). Agents whose names convert to the same
slug also take the end of their id. The decision here is unchanged.

## Context

ADR-0082 shipped a store→agent binding whose items materialised into the YNH bundle under
`agents/<slug>/references/<store-name>/<item-name>`. Under the harness model,
this directory is **off-model**:

- **Agents are single-file orchestrators.** An agent is `agents/<slug>/agent.md` — a body that
  INCLUDES skills. It carries no `references/ scripts/ assets/` of its own. Only **skills** carry
  those siblings (the agentskills.io shape). No YNH harness reads `agents/<slug>/references/`;
  nothing on the runtime side resolves it. It was a directory we invented.
- **The store name leaked into the path.** `references/<store-name>/<item>` baked the store's
  name into the bundle tree. A skill body authoring `./references/<item>` would break the moment
  the owner renamed the store — provenance (which store) had been encoded as path structure.

The pull ADR-0082 was chasing is real: a Collective skill should reach parity with a full
agentskills.io skill — a `SKILL.md` body PLUS real `references/` material. The fix is to bind the
store to the **skill** (where `references/` actually lives) and lay the items down flat.

## Decision

### 1. A new context kind: `skill` — the PACKAGING grain

`store_bindings.context_kind` gains `'skill'` (joining `collaboration | project | agent`). The
`context_id` is the **skill's id** (skills are addressed by id throughout the API; the CLI/web
resolve skill **name → id**, so no UUID is typed — the standing rule). Only the **store grain**
is meaningful: a whole crate packages with the skill; there is no item→skill rung (rejected at
validation).

Two grains now describe a store's relationship to the harness:

- **`skill` = packaging grain.** The store's items ship in every YNH bundle that carries the
  skill. This is what fills `references/`.
- **`agent` = runtime grain** (re-meaning of ADR-0082). The store is material available to the
  agent **live at runtime** — it no longer travels in the bundle download. Runtime consumption
  (an agent consulting items mid-answer) lands with the future scripts-execution work; the
  binding records the intent now.

### 2. Binding authz: owner-only, same shape as the agent grain

The guard flows through the store's **workspace**: the caller already owns the store (the store
endpoints check it), so they own its workspace. The skill must live in **that same workspace**.
An absent skill or a cross-workspace one is **silently denied** (404, never a 403 that confirms
existence) so a workspace's skills are not enumerable through the binding endpoint. This mirrors
the agent grain's owner-private posture. `GET /v1/skills/{id}/stores` is the owner-only read.

### 3. Export semantics: bound stores → `skills/<name>/references/` (FLAT)

The synthetic git bundle is assembled per **plugin** (`githttp.go::assembleBundle`), which now
collects the de-duplicated skill set it already renders SKILL.md for, and for each skill resolves
its store-grain `skill` bindings and materialises their items:

    skills/<name>/references/<item-name>     # one file per file item — FLAT, no store segment
    skills/<name>/references/links.md        # ONE merged manifest of all link items

**Why flat — the store name NEVER appears in a bundle path.** A skill body authors
`./references/<item>`; those paths must survive a store rename. **Provenance lives in the binding
record**, not the bundle tree. So the bundle path is `references/<item>` with no store segment.

**Collisions fail loud.** Because all of a skill's stores share one `references/` namespace, two
stores carrying the same item name is a genuine ambiguity, not something to silently
disambiguate by re-introducing a store segment. The export **fails the whole bundle** with an
actionable error naming **both stores and the item** (matching ADR-0082's fail-loud, never-ship-
partial contract and the existing collision-shaped failures in `store_export.go`).

**Link items merge into one `links.md`, sectioned by source store INSIDE the file.** Links carry
no bytes (ADR-0079), so they cannot be files in the tree. One `references/links.md` per skill
lists every bound store's links under a `## <store name>` prose section — provenance as prose,
never as path structure. Sections are ordered deterministically by store name.

**Streaming + the size cap.** Items stream through the same adapters the read path uses (native
decrypts inline; github-repo/s3 fetch from the backing system) at export time. The total
packaging material is capped at **64 MiB** across all of a skill's bound stores
(`maxSkillGroundingBytes` — the renamed `maxAgentGroundingBytes`); the per-item native cap stays
25 MiB (ADR-0079). The cap is a real ceiling: assembly stops and the bundle **fails** once it is
reached.

**Fail loud, never ship partial.** A packaging fetch failure — unreachable backend, decrypt
error, the size cap, or a name collision — **fails the whole export** with an actionable error.
A signed YNH bundle must never silently ship a partial harness.

### 4. What is removed (0.x: remove, don't retire)

- `appendAgentGrounding` and the `agents/<slug>/references/` materialisation in
  `store_export.go`, and its call in `githttp.go::assembleBundle`.
- The export-only `AgentGroundingStores` query (nothing else used it) — replaced by
  `SkillPackagingStores`.

What **stays**: the store→agent binding CRUD, the owner-only `GET /v1/agents/{id}/stores`, and
the web/CLI affordances to bind/unbind a store to an agent — narrowed to the runtime grain.

## Consequences

- A skill now reaches agentskills.io parity through a binding: its `references/` fills from a
  Store, with stable paths and provenance kept off the path.
- Renaming a store no longer risks breaking a skill body's `./references/...` citations.
- The agent grain becomes honest: it claims runtime availability, not a bundle directory no
  harness reads.
- A skill shared across agents carries its packaging exactly once (the dedup set drives it), with
  no cross-agent leakage — the worry that motivated ADR-0082's agent-level placement dissolves,
  because packaging now belongs to the skill it ships with.

## Alternatives considered

- **Keep `agents/<slug>/references/`, just drop the store segment.** Rejected: the directory
  itself is off-model — no harness reads it. Flattening a path nobody loads is not the fix.
- **`skills/<name>/references/<store-name>/<item>` (store segment retained).** Rejected: bakes
  the store name into authored paths and breaks on rename. Provenance belongs in the binding.
- **Auto-disambiguate colliding names (suffix, or per-store subdir on collision).** Rejected:
  silent magic in a signed bundle. Fail loud and let the owner rename — the harness contract is
  predictability.
