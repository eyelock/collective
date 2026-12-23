# ADR-0082: Store→agent binding — grounding crates carried in the YNH bundle

**Status:** Accepted
**Implementation:** Shipped — the `agent` context kind for `store_bindings`, owner-only
bind/unbind/list, and the export rung that materialises an agent's bound stores into
its YNH bundle under `agents/<slug>/references/`.
**Date:** 2026-06-05
**Extends:** ADR-0079 (the Store spine — this is the "Agent read-access" future rung it named)
**Builds on:** ADR-0062 (the plugin/skills model + the synthetic git bundle — `githttp.go`),
ADR-0070 (partner integration creds — the external adapters stream through them), ADR-0074
(party-guard idiom)
**Superseded by:** ADR-0085 — the bundle-placement portion only (the `agents/<slug>/references/` materialisation in §4). Agents are single-file orchestrators that INCLUDE skills; only skills carry `references/`, so packaging moves to the skill grain and the flat `skills/<name>/references/` layout. The store→agent BINDING itself survives, narrowed to the RUNTIME grain (material available to the agent live at runtime); the double-ownership guard and owner-private read (§2/§3) stand. 
## Context

ADR-0079 shipped the Store spine with two binding grains (store→context,
item→conversation) and context kinds `collaboration | project`. Its "Future rungs"
section named **Agent read-access** — "agents consulting bound reference material; the
bridge to the scripts/skills work." That is the rung this ADR builds.

The pull is concrete: a Collective skill (ADR-0062) ships as a `SKILL.md` body plus the
agentskills.io `references/` / `assets/` / `scripts/` siblings — which today are empty
`.gitkeep` stubs in the synthetic git bundle (`githttp.go`). A full agentskills.io skill
carries real reference material alongside the body. Binding a store (crate) to an **agent**
and materialising its items into that agent's bundle closes the gap: the agent's grounding
material now travels in the export, exactly as a hand-authored skill's `references/` would.

## Decision

### 1. A new context kind: `agent`

`store_bindings.context_kind` gains `'agent'` (joining `collaboration | project`). The
`context_id` is the **agent's id** — agents are addressed by their id throughout the API
(`/v1/agents/{id}`); there is no separate public id to mint (unlike a collaboration's
`outbox_id`). The CLI/web resolve agent **name → id** so no UUID is ever typed (the standing
"no UUIDs in the UI" rule).

Only the **store grain** is meaningful for an agent (a whole crate grounds the agent). The
item grain stays conversation-only; an item→agent reference has no rung-1 meaning and is
rejected at validation.

### 2. Binding means: the agent's owner curates which crates ground the agent

The guard is **double ownership**: the caller must own the **agent** (`agents.owner_partner
== caller`) AND own the **store** (workspace owner). Both resolve to the same partner in the
one-workspace-per-partner model, but they are checked independently so the intent is explicit
and the guard survives a future multi-owner workspace.

### 3. Visibility: owner-private until runtime retrieval exists

Agent-bound stores are **visible to the agent's owner only**. Unlike a collaboration/project
binding — where the *point* is to let the other parties read the crate — an agent binding is
**curation**, not sharing: it declares what grounds the agent, for the owner and for the
export. There is no consumer-facing read of an agent's grounding crates at this rung. This is
recorded deliberately: when runtime retrieval lands (an agent consulting items DURING an
answer), *that* rung decides whether a consumer ever sees the grounding set; until then the
default is **NO** — owner-private. The party-guarded context read
(`GET /v1/contexts/{kind}/{id}/stores`) therefore does **not** accept `kind=agent`.

### 4. Export semantics: bound stores → `agents/<slug>/references/`

The synthetic git bundle is assembled per **plugin** (`githttp.go::assembleBundle`), which
walks each plugin agent. For each agent, its store-grain `agent` bindings are resolved and
their items materialised under the **agent's** directory:

    agents/<slug>/references/<store-name>/<item-name>     # one file per file item
    agents/<slug>/references/<store-name>/links.md        # manifest of link items (if any)

**Why agent-level, not skill-level `references/`.** The agentskills.io convention places
`references/` inside a *skill* directory. But a Collective skill is **shared across agents**
(skills are workspace-scoped; many agents enable the same skill), whereas a grounding crate is
bound to **one agent**. Materialising a crate into `skills/<name>/references/` would leak one
agent's curated material into every other agent that shares the skill. Agent-level
`agents/<slug>/references/` keeps the grounding scoped to exactly the agent it was bound to.
The agentskills.io shape is preserved (a `references/` tree of context-loadable docs); only
its *parent* differs, because the *binding's* grain is the agent.

**Why all file items land in `references/`, not split across `assets/`.** The agentskills.io
split is `references/` = docs loaded into context, `assets/` = files used verbatim in output.
A curated grounding crate is a **reading** concern (material the agent consults), so every file
item maps to `references/`. We do **not** infer `assets/` from content type at this rung
(a brittle guess); a later rung can add an explicit per-item disposition if a real `assets/`
need appears. Recorded so the single-directory choice is a decision, not an oversight.

**Link items** carry no bytes (ADR-0079: links are backend-independent URL rows). They cannot
be a file in the tree, so each bound store's links collapse into one
`references/<store-name>/links.md` manifest (title → URL), keeping the reference visible to the
agent without inventing a fetch.

**Streaming + the honest size cap.** Items stream through the same adapters the read path uses
(native decrypts inline; github-repo/s3 fetch from the backing system) at export time. The
total grounding material added to a bundle is capped at **64 MiB** across all of an agent's
bound stores (`maxAgentGroundingBytes`); the per-item native cap stays 25 MiB (ADR-0079). The
cap is a real ceiling, not advisory: assembly stops adding once it is reached and the bundle
**fails** (see next).

**Fail loud, never ship partial.** A bundle whose grounding fetch fails — an unreachable
github-repo/s3 backend, a decrypt error, or the size cap exceeded — **fails the whole export**
with an actionable error naming the store and item. A YNH bundle must never silently ship
*some* of an agent's grounding material; a partial harness is worse than a failed download
because the gap is invisible to the recipient.

### 5. What is NOT built here

**Runtime retrieval** — an agent *consulting* its bound items while answering — is explicitly
**out of scope**. This rung is **curation + export**: the owner declares the grounding set and
it travels in the bundle. Retrieval (embedding/search/inline-context injection during an
interaction) is the D1/evals-era follow-up; it is where the owner-private vs consumer-visible
question (§3) is actually decided. Recording the boundary here keeps the rung honest: a bound
crate grounds the *exported harness's* agent, not (yet) the *platform-hosted* agent mid-answer.

## Consequences

- The empty `references/.gitkeep` stub stops being a placeholder for agents that have bound
  crates — it carries real material. Agents with no agent bindings are unchanged (the stub
  stays; nothing is added).
- A Collective skill bundle now reaches parity with a hand-authored agentskills.io skill: body
  + real `references/`. This is the "materially equal to a full agentskills.io skill" property.
- Export grows a backend round-trip per bound store. The size cap + fail-loud contract keep a
  slow/oversized crate from silently bloating or corrupting a download.
- The `agent` kind is additive: `collaboration | project` semantics, their public ids, and the
  party-guarded context read are untouched.

## Alternatives considered

- **Skill-level `references/` (`skills/<name>/references/`).** Rejected — leaks one agent's
  curated crate into every agent sharing the skill (§4).
- **Infer `assets/` vs `references/` from content type.** Rejected as a brittle guess; all
  curated files are reading material at this rung (§4). An explicit disposition can arrive
  later if a real output-asset need appears.
- **Make agent-bound crates consumer-visible now** (mirror the collaboration/project read).
  Rejected — without runtime retrieval there is no consumer surface that consults them, so the
  only effect would be leaking the owner's curation. Deferred to the retrieval rung (§3, §5).
- **A separate `agent_grounding` table.** Rejected — `store_bindings` already models
  store→context with a polymorphic `(context_kind, context_id)`; `agent` is one more kind, no
  new table.

## References

- ADR-0079 — the Store spine (this extends its "Agent read-access" future rung)
- ADR-0062 — the plugin/skills model + the synthetic git bundle (`githttp.go`)
- ADR-0070 — partner integration credentials (the external adapters stream through them)
- ADR-0074 — the party-guard idiom (ownership is the agent context's guard)
