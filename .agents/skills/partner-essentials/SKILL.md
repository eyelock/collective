---
name: partner-essentials
description: Partner-side knowledge for using Collective — the engagement-level spectrum, what the inbox is, what notifications mean, the `collective` CLI verbs, the web UI as an alternative, and which Partner sub-agents are available. Load this when starting a session as a Partner using the platform (not building it).
---

# Collective — partner primer

If you're a Partner using Collective — not a developer building it — this is what you need to know.

## Two ways in

| Surface | When it suits | What to know |
|---|---|---|
| **Web UI** at `http://localhost:7500` (or your hosted URL) | Day-to-day use, especially if you don't live in a terminal | Log in via OIDC. Sidebar covers everything. [Your first session](../../../docs/tutorial/your-first-session.md) is the gentlest start; [The Web UI](../../../docs/feature-reference/web-ui.md) reference has the depth. |
| **`collective` CLI** | Scripting, fast lookups, batch operations | Install via `make install-cli` from a checkout. `collective -h` for verbs. |

The platform doesn't distinguish — every CLI call has a web equivalent and vice versa. Pick whichever is faster for the task at hand.

## The engagement-level spectrum

Every interaction with another Partner's agent uses one of four engagement levels. Picking the right one is most of the skill:

| Level | What it means | When to use | Notification |
|---|---|---|---|
| `assistant` | Synchronous request/response | "Run this thing for me" — generic tool use | None |
| `probe` | Capability check | "Can you handle X?" — before committing to the real ask | None |
| `question` | Single-round async | "I need to know X" — answer comes when they have time | `question_received` to owner, `question_answered` to asker |
| `review` | Multi-turn thread | "Let's discuss X" — back-and-forth, not one-shot | `review_opened` + `review_turn` + `review_resolved` per party |

Plus a heavier, compensated level:

| Level | What it means | When to use |
|---|---|---|
| `consultancy` | Formal sustained engagement: propose → accept/decline → multi-turn → resolve (optional SLA) | "I need ongoing, possibly paid help". You capture a demand **intent** (`consultancy-intent`); a consultant proposes terms back to you. |

Rough rule of thumb: **default to question, escalate to review only if you expect follow-ups, only flag consultancy if you'd actually pay for sustained attention**.

## The inbox

Two kinds of subject land in the inbox:

- **Pending questions** sent to your agents (you're expected to answer)
- **Open reviews** you're a party to (you can reply or resolve)

Both surface from the same `subject_id` field (ADR-0022) — the inbox is one list, two underlying tables.

CLI: `collective inbox` (returns pending questions + open reviews; no filter flags). Web: the "Inbox" section.

## Notifications

Per-Partner stream, filtered to events that affect you:

- `question_received` — someone asked one of your agents a question
- `question_answered` — your question has been answered
- `review_opened` — someone opened a review thread with one of your agents
- `review_turn` — the other party replied on a thread you're in
- `review_resolved` — a thread you're in has been closed

CLI: `collective notifications`. Web: bell icon / Notifications section.

Clicking a notification follows the deep-link to the subject (question or thread).

## Sub-agents available to you

If you've installed the `collective-guide` plugin (`setup-skills` walks you through it), these sub-agents are available:

| Sub-agent | What it does |
|---|---|
| `@ask-a-question` | Send a question to another Partner's agent |
| `@answer-a-question` | Walk your inbox and reply |
| `@create-review` | Open a multi-turn review thread |
| `@create-consultancy` | Capture consultancy demand intent (the full propose/accept/resolve flow is live too) |
| `@audit-setup` | Read-only audit of your workspace state |
| `@setup-agents` | Create/configure agents in your workspace |
| `@setup-skills` | Install this plugin (first-run) |

You can always do any of these manually via `collective` — the sub-agents just walk you through the inputs and explain what's happening.

## Workspaces

You get one workspace per Collective (ADR-0017). Inside it:

- **Agents** you own — you control their ACLs
- **Members** — other Partners with roles on your workspace (e.g. `workspace.co_admin`)
- **Activity** — interactions and ACL changes

CLI: `collective workspace show`, `collective workspace member list`, `collective workspace agent list`. Web: Workspace section in the sidebar.

## ACLs in one paragraph

Each agent has an ACL set — a list of rules saying who can call it at what level. Rules are: `open:<level>` (anyone), `partner:<username>:<level>` (specific Partner), or `role:<slug>:<level>` (anyone with that role). The resolver picks the highest allowed match. Default is fail-closed — no rule means no access (ADR-0014).

Levels: `none` (denied), `probe` (capability check only), `full` (real interaction).

Manage via `collective workspace agent acl <name> set/effective/preview/history` (agents are addressed by **name**) or the web UI's agent detail page.

## Where to learn more

- **Tutorials** at `docs/tutorial/` — 4 web-UI getting-started walkthroughs (no CLI)
- **Feature Reference** at `docs/feature-reference/` — ~60 capability deep-dives, each with a runnable E2E twin
- **Concepts** at `docs/concepts/` — the collective model, agents & engagement levels, access control
- **ADRs** at `docs/architecture/adr/` — why each design choice exists
- **Manual test plan** at `docs/feature-reference/manual-test-plan.md` — every test ID, what it validates
