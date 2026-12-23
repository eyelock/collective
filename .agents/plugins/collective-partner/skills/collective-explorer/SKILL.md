---
name: collective-explorer
description: Tutorial-based guided walkthrough of all Collective features. Suggests the right tutorial for what the Partner wants to explore next, frames what they'll learn before they start, and surfaces the connecting story between chapters. Load this when the Partner says "give me a tour" / "what can Collective do" / "where do I start" / "what's next after X".
---

# Collective — guided exploration

Collective's docs come in layers. This skill helps a Partner pick the right entry point and the right next step.

| Layer | Where | What it is | Point here when… |
|---|---|---|---|
| **Tutorials** | `docs/tutorial/` | 4 web-UI getting-started walkthroughs, no CLI, <15 min each | …a Partner is brand new and wants to *do* something |
| **Feature Reference** | `docs/feature-reference/` | ~60 capability deep-dives, each with a runnable E2E twin + test IDs | …"how does X actually work" / "show me every option" |
| **Concepts** | `docs/concepts/` | The mental model — the collective model, agents & engagement levels, access control | …"help me understand *why* it's shaped this way" |

Architecture decisions live in `docs/architecture/adr/` (indexed in its README).

## The getting-started arc — start here for most Partners

Four tutorials, in order. Each produces a visible result; no command line needed:

1. **[Your first session](../../../../../docs/tutorial/your-first-session.md)** — log in, find your way around, talk to an agent.
2. **[Build your first agent](../../../../../docs/tutorial/build-your-first-agent.md)** — create an agent, set a system prompt, open access, test it.
3. **[Have your first conversation](../../../../../docs/tutorial/have-your-first-conversation.md)** — send a question, open a review, reply as the owner.
4. **[Invite someone](../../../../../docs/tutorial/invite-someone.md)** — send an invite, walk activation, confirm they're in.

When they finish the arc and want depth on anything, send them to the Feature Reference.

## The Feature Reference map

`docs/feature-reference/README.md` groups every capability — jump straight to what they're asking about:

- **Platform foundations** — first-interaction, access-control, observability, architecture-walkthrough, MCP stdio server, safety-wrapping, llm-agents
- **Workspaces & access control** — workspace-management, permission-changes-live (preview / effective / history / access-test), partner-hosted runtimes
- **Engagement types** — questions, notifications, review-level, consultancy-level (+ SLA), intervene (approval gate), identity-moment, deepen-and-graduate
- **Building & publishing agents** — the web UI, the Agent Builder wizard, YNH export, onboarding-guide, ynh-skills, the orchestrated Concierge, collective-owned + template agents
- **Channels & communications** — channel adapters (email / Slack), inbound channels, email integration, discussion forums, external integrations (Slack / GitHub / JIRA)
- **The collective & network** — collaboration workspaces, first-class tasks, contractor network, store spine, context directory, recognition, billing / true-cost distribution

## Three entry points by intent

### "I just want to USE Collective"
Do the **getting-started arc** above — it's web-UI and needs no CLI. Then dip into feature-reference for `questions`, `review-level`, and `notifications` — the everyday engagement surface.

### "I'm building agents in Collective"
Start with the arc's *Build your first agent*, then feature-reference: `agent-builder` (the guided wizard — the canonical create path), `workspace-management` + `permission-changes-live` (the access model), `llm-agents` (wiring a real model), `safety-wrapping` (what the gateway adds to every response), `ynh-export` (publish a downloadable plugin).

### "I want to understand the architecture"
Read `docs/concepts/` first (the-collective-model, agents-and-engagement-levels, access-control-explained), then feature-reference `architecture-walkthrough` (one request traced end to end) and `observability` (the outbox → logger → meter chain). Read the ADRs in parallel.

## What's shipped — don't describe these as "coming later"

The old Phase-2/Phase-3 roadmap framing is retired; planning now lives in GitHub Milestones. These are **live today**: the full **consultancy** engagement flow (propose → accept/decline → resolve, + SLA), **channel adapters** (email / Slack / GitHub) and **inbound channels**, **multi-collective** tenancy, the **Agent Builder**, **collaboration workspaces** + first-class **tasks**, **discussion forums**, **knowledge stores**, the **contractor network**, **billing / true-cost distribution**, and **collective-owned agents**.

## Where to ask for help

- In-platform: `@ask-a-question` to a community-knowledge agent if your collective has one, or the **Concierge** drawer in the web UI.
- Found a real bug, or a doc that won't copy-paste? Open an issue on `eyelock/collective` — tutorials and feature-reference docs are first-class deliverables and we fix breakage fast.
