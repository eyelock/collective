# ADR-0131 — Bundle skills are agent-derived (read-only) plus plugin extras; both ship

**Status:** Accepted
**Implementation:** Implemented (PR #337)
**Date:** 2026-06-25
**Amends:** ADR-0062 (the plugin/skills/ynh model — clarifies how a bundle's skill set is composed once skills became workspace-scoped via the `plugin_skills` junction, and fixes the auto-created-plugin seam)
**Relates:** ADR-0095 (template-copy/backfill of agent config), ADR-0085 (skill packaging stores — the per-skill store items that ride each shipped skill)

---

## Context

ADR-0062 introduced the plugin as the installable unit: agents + skills, assembled into a ynh harness and served over the authenticated git endpoint. In that original schema a skill carried a `plugin_id` directly. A later migration (`20260527200000_skill_workspace_scope`) made skills **workspace-scoped** and split the plugin relationship into a junction table, leaving two distinct skill relationships:

- `agent_skills (agent_id, skill_id, enabled)` — which workspace skills are active on which agent.
- `plugin_skills (plugin_id, skill_id)` — skills attached directly to a plugin.

Three problems surfaced from this split, all visible on an **auto-created** bundle (a plugin minted by `EnsureAgentPlugin` so any agent — including wizard-built ones — has an installable bundle and `ynh install` command):

1. **The downloadable bundle assembled skills from `agent_skills` only.** Anything in `plugin_skills` was *never* shipped — yet the plugin page let you add, edit, and delete those skills and told you they were part of the bundle. The editable layer was a lie.
2. **The plugin page's "Skills" section read `plugin_skills`,** which is empty for an auto-created plugin, so a bundle whose agent had several enabled skills displayed "No skills yet" — even though those skills *did* ship. The page contradicted the artifact.
3. **`EnsureAgentPlugin` seeded an empty description** and the primary-agent picker never rendered the (correctly stored) `primary_agent_id` because the template read the wrong JSON key — so an auto-created bundle looked unconfigured.

The root confusion: there was no single answer to "what skills are in this bundle, and which can I edit here?"

## Decision

**A bundle's skill set is the union of two layers, and the bundle download ships both:**

1. **Agent-derived skills (automatic, read-only on the plugin page).** The enabled `agent_skills` of the primary agent and every secondary agent in the bundle. These always ship. They are owned and edited on the agent's own *Skills* tab — the plugin page only *shows* them (attributed to their agent), it does not edit them.
2. **Plugin extra skills (manual, editable on the plugin page).** `plugin_skills` — skills attached directly to the bundle on top of the agent layer. The plugin page's New / Edit / Delete operate on this layer.

The shipped set is `agent_skills ∪ plugin_skills`, **deduplicated by skill ID** (a skill that is both an agent skill and a plugin extra ships once). Concretely:

- **Bundle assembly** (`assembleBundle`) computes one deduped ship set — agent skills in agent order (primary first), then plugin extras — and drives `plugin.json`, every `SKILL.md`, and store packaging from it. `loadBundle` fetches plugin extras with their encrypted bodies (`ListSkillsForPluginWithBody`) so they decrypt and render like any other skill.
- **The plugin page** renders two groups: a read-only "Skills from agents" table (a new `GET /v1/plugins/{id}/agent-skills` listing the union across the bundle's agents) above the editable "Additional skills" table backed by `plugin_skills`.
- **`EnsureAgentPlugin`** seeds the auto-created plugin from its agent: the agent's `description` is copied (not left empty), and the agent is set as `primary_agent_id`. Carry-over is **create-time only** — it does not re-sync on later renders, so a deliberately-cleared description is not re-populated.

## Consequences

- The plugin page now tells the truth: every skill it lists is a skill that ships, and the read-only/editable split makes ownership obvious (agent layer is edited on the agent; extras here).
- Plugin extras (`plugin_skills`) ship for the first time. Existing plugins with extra skills will start including them in the next bundle download — a behavior change, but the intended one (the UI always claimed it).
- Auto-created bundles arrive configured: description carried from the agent, primary agent shown and selectable, agent skills visible.
- The primary-agent fix is a pure render fix, so it heals **existing** plugins on reload (the `primary_agent_id` was always stored). The description carry-over is create-time only, so **existing** auto-plugins keep their empty description until edited.
- Carry-over is a snapshot, not a binding: editing the agent's description later does not change the plugin's, and toggling an agent skill is reflected live in "Skills from agents" (it is derived, not copied).

## Alternatives considered

- **Snapshot-copy `agent_skills` into `plugin_skills` at creation.** Rejected — it makes the page non-empty but drifts the moment an agent skill is toggled, and conflates the two layers whose whole value is being distinct (derived vs. curated).
- **Show only `plugin_skills` and leave agent skills off the page (status quo).** Rejected — the page would keep contradicting the shipped artifact for every auto-created bundle.
- **Backfill empty descriptions on every `EnsureAgentPlugin` call.** Rejected — `EnsureAgentPlugin` runs on every bundle-fragment render, so re-seeding would fight a user who intentionally cleared the field. Carry-over stays create-time only.
