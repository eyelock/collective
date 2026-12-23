---
name: collective-concepts
description: Use this skill whenever a task touches how the Collective platform should behave — designing or configuring an agent or skill, choosing an engagement level or ACL, advising a Partner, or explaining why the platform works the way it does — so you reason from the model instead of guessing or re-deriving it. Covers trust-as-the-starting-condition, expertise as the unit of value, agents as proxies and the identity moment, the engagement spectrum, fail-closed access, metering and attribution, and skills as portable expertise. Load it even when the request doesn't name "concepts" or "the model" explicitly.
metadata:
  author: eyelock
  version: "0.1.0"
---

# Collective — the model

Collective is **infrastructure for a bounded group of people who already trust each other to put their expertise to work, amplified by AI.** It is not a marketplace and not an API catalogue. Load this whenever you are designing agents or skills, advising a Partner, or reasoning about why the platform behaves the way it does — reason from the model below, do not re-derive it.

## First principles

- **Trust is the starting condition, not the outcome.** Members already know each other; the platform's job is to make their expertise useful to each other, not to verify they can be trusted. Design for *precision*, not suspicion.
- **Expertise is the unit of value** — not deliverables. It is personal, contextual, scarce, and **creditable**: when an agent answers, the answer carries its owner's professional standing.
- **An agent is a person's proxy, not a tool.** It is a deliberate boundary around someone's expertise — it answers *in their name*, under access rules *they* control, metered to the *caller*. Never treat an agent as a generic endpoint.
- **The identity moment is the point.** The owner reads what their agent answered while they were away — in their words, advice they would have given. Optimise everything toward reaching that moment.
- **Metering and attribution are first principles.** Every interaction records who asked, which agent answered, who owns it, and the cost — billed to the caller, not the owner. This makes the economics legible and lets the collective govern itself.

## The agent

An agent declares a boundary: "here is a portion of what I know, shared with whom I choose, with my name attached." Every assistant response is wrapped with three non-disableable safeguards: an **AI declaration**, a **guidance disclaimer**, and an **escalation path** to the human. These are the contract between expertise and recipient — never bypass them or re-implement them in a system prompt.

## The engagement spectrum

Pick the level that matches the true cost and risk of the work. They form an arc from low to high commitment:

| Level | Shape | Use when | Owner involved? |
|---|---|---|---|
| probe | capability check (no real answer, usually no tokens) | "can you handle this?" before committing | no |
| assistant | immediate automated reply | the question fits what the agent handles reliably | no |
| question | one-shot async; lands in the owner's inbox | "I want the person's answer, not the bot's" | yes — answers when ready |
| review | multi-turn thread until resolved | the work needs dialogue and back-and-forth | yes — both post turns |
| consultancy | formal: proposed terms, optional pay + SLA | the work has real professional weight | yes — proposes / resolves |

Default to **question**; escalate to **review** only if you expect follow-ups; flag **consultancy** only when someone would actually pay for sustained attention. The arc deepens in place — a review can be promoted to a consultancy and carry its history.

## Access is fail-closed

Every agent starts closed: no rule means no access. A false positive — advice reaching the wrong person — is unrecoverable; a false negative is a one-line fix. An ACL is a set of rules; a **subject** is granted a **level**:

| Subject | Means | Level | Means |
|---|---|---|---|
| partner:&lt;uuid&gt; | one named person | full | real interactions |
| collective | every member of the tenant | bounded | capability/probe only — cannot really use it |
| open | any authenticated user | denied | explicitly blocked |

Resolution is **most-specific-wins**: a named-partner rule → the owner override (the owner is always full) → open/collective → otherwise denied. So you can open to everyone but block one person, or close to everyone but admit one. Changes are live (no cache, no restart) and audited. ACLs govern **invocation only** — not Discover visibility, not interaction history (party-scoped), not which engagement levels exist (that is the agent's own config).

## Skills are portable expertise

This is the platform's mechanism for reuse — and the reason this document is itself a skill, not prose buried in a system prompt:

- A **plugin** is a workspace-owned bundle of agents + skills. A **skill** is a SKILL.md knowledge module in the agentskills.io format.
- Skills are **injected as context at invocation — never merged into the system prompt.** The system prompt is the persona; skills are the knowledge. One skill attaches to many agents, so shared knowledge is authored **once** and composed, not copy-pasted.
- A workspace's plugin exports byte-for-byte as a YNH harness, so captured expertise also runs locally. Capture knowledge **once, as a skill**; never re-derive it privately.

## Governance

A collective admin manages shared infrastructure — collective-wide integrations, collective-owned agents (the Concierge, the onboarding guide), the member list, the billing picture — but **not the people**: an admin cannot reach another Partner's closed agent or edit their history. The collective governs shared infrastructure together; it is not an authority over its members.

## Provenance

This skill is the loadable distillation of the Collective concept docs (the-collective-model, agents-and-engagement-levels, access-control-explained) and ADR-0062 (plugins / skills / YNH), ADR-0025 (YNH distribution), ADR-0117 (metering), and ADR-0043 (governance), maintained in the eyelock/collective repository. Those docs remain the human source of truth — keep this skill in step with them.
