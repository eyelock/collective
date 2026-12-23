# ADR-0106 — Platform agents are born per-collective and addressed by name

**Status:** Accepted  
**Date:** 2026-06-13  
**Closes:** #222  
**References:** ADR-0094 (collective-owned agents), ADR-0095 (template agents), ADR-0098 (agent context URLs)

---

## Context

ADR-0094 made `concierge`, `agent-builder`, and `onboarding-guide` **collective-owned** by flipping c0's fixed-UUID rows (migration `20260607080518`). ADR-0095 made `tell-me-a-joke` / `tell-me-a-secret` **collective-owned templates**, copied into each partner's workspace at birth.

The #217 lifecycle-invariant sweep found that `provision-collective` (PR #226) seeds the template pair into every new collective — but **not** the platform trio — and that the web addressed the trio by their **c0 fixed UUIDs** (`services/web/handlers_welcome.go`). A collective other than c0 therefore had a **broken `/welcome` guide**: the hardcoded onboarding-guide UUID belongs to c0, so tenant scoping rejected every "ask the guide" turn. It was filed as #222.

There are **two kinds** of collective-owned agent, and the distinction is load-bearing:

- **Constitutional** — `concierge`, `agent-builder`, `onboarding-guide` (`is_template=false`). **One shared instance per collective.** Partners *use* them (the agent adapts to the caller — e.g. onboarding-guide reads their progress) but only collective admins *edit* them (`agent:manage_collective`). Never copied per-partner. They are the platform's own machinery and are **approval-exempt** (ADR-0094 keys the exemption on `owner_scope='collective'`).
- **Template** — `tell-me-a-joke`, `tell-me-a-secret` (`is_template=true`). **Copied into each partner's workspace** at birth (ADR-0095); the partner owns and may completely change *their copy*.

Seeding the trio with fresh per-collective UUIDs cannot fix #222 on its own while the web resolves them by fixed UUID — the new rows would never be found. Name-based resolution has to land in the same change.

---

## Decision

### 1. c0 is the reference collective; new collectives are copied from it

`provision-collective` births a new collective by copying **every `owner_scope='collective'` agent from c0** — both kinds — preserving `name` / `description` / `classification` / `system_prompt` / `response_field` / `is_template` and the agent's ACLs, with **fresh UUIDs** and `NULL` `owner_partner` / `workspace_id`; any c0-local `plugin_id` link is dropped. One generic rule (`SeedCollectiveAgents`) seeds both kinds — the hardcoded starter-template list from #226 is removed.

- Idempotent by `(collective_id, name)` on the ADR-0094 partial unique index. Re-running is the **backfill path** for a collective born before this; seeding **c0 into itself is a no-op** (every row conflicts).
- **Verify-after** asserts (a) c0 actually defines the constitutional trio — *names are the contract* — else no collective can be made whole, and (b) every agent c0 defines now exists in the new collective.
- The existing ADR-0095 copy-on-create machinery is unchanged: at partner birth, `copyTemplateAgents` copies the `is_template` agents per-partner; the constitutional trio (`is_template=false`) are correctly **not** copied.

### 2. Names are the addressing contract

The gateway already dispatches the platform agents' canned probe/invoke paths **by name** (`services/gateway/agent_invoke.go`). The web now resolves them by **`(collective, name)`** via the ADR-0098 list lookup (`agentContextFor` → `collectiveAgentID`), never a fixed UUID:

- `/welcome` resolves `onboarding-guide`; the FR56 permission demo resolves the `tell-me-a-joke` **template** (so the cross-owner `open=full` lesson is preserved).
- Discover hides `concierge` and `onboarding-guide` by **name + `owner_scope='collective'`** (their ids differ per collective); `agent-builder` stays browsable — members open reviews with it directly.
- The fixed-UUID CLI hints are removed from `welcome.html` (the no-UUIDs-in-UI rule); the page links the onboarding-guide's `/agents/collective/onboarding-guide` context page instead.

The gateway/registry API is unchanged — `/v1/interact` is still UUID-addressed; only the **web** resolves names, so existing E2E is unaffected.

### 3. Tooling, not migration

New collectives get the trio from `provision-collective`; c0 keeps them from migration `20260607080518`. **No new schema migration touches c0** — the same call #217/#226 made.

---

## Consequences

- A fresh collective is **whole**: `/welcome`'s guide works, the front door and builder exist, and Admin → Collective agents lists all three.
- Marking any agent `owner_scope='collective'` in c0 propagates it to **every future collective for free** — no code change. `is_template` chooses per-collective singleton (`false`) vs also-copied-per-partner (`true`). The partner→collective **ownership-transfer** path (convert any partner agent into a collective agent, template or not) is filed separately as its own issue + ADR.
- `provision-collective` now **reads c0 at birth time**, so c0 must remain the healthy reference collective; its verify-after refuses to birth a collective when c0 is missing a constitutional agent.
- Re-running `provision-collective` against an existing collective is the supported repair/backfill path (idempotent by name).
