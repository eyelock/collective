---
name: report-a-problem
description: Use this skill when a Partner wants to report a problem with Collective or give feedback — a bug, a page that errors, a broken tutorial, an agent that gave a wrong answer or won't respond, or just "this isn't working" / "is this a bug or is it me" / "where do I report this" / "where does feedback go". Trigger even when they don't say "bug" or "report" but are clearly describing something wrong. Do NOT use it for ordinary how-to about using Collective (how to open a review, ask a question, find an agent, set access) — that's a usage question, not a problem report. Not for a contributor who found a bug in the repository's code while working on it (collective-dev). It triages the report (usage question vs misbehaving agent vs platform bug vs feedback vs something sensitive), routes each to the right place, and helps write a report that won't bounce back.
metadata:
  author: eyelock
  version: "0.1.0"
---

# Report a problem

Help the Partner get their problem to the right place. Most "it's broken" reports are one of four things, and each goes somewhere different — **triage first**. Ask one quick question if it isn't clear which.

## Route by what kind of problem it is

| What happened | Where it goes |
|---|---|
| **"How do I…?"** — you're unsure how to do something (not a fault) | Ask the **Concierge** ("Ask the Concierge" in the web UI), or take the tour via the collective-explorer skill. This is a question, not a bug. |
| **A Partner's agent answered badly, was wrong, or won't respond** | Contact **that agent's owner** — they are accountable for their agent. Send a `question`, or open a `review` if it needs back-and-forth. (Web: the agent's page → ask / open review. CLI: `collective ask` the agent by name.) |
| **The platform itself is broken** — a page errors, a feature misbehaves, a tutorial or doc won't work | Open a **GitHub issue** at https://github.com/eyelock/collective/issues. Use the checklist below. |
| **Feedback, an idea, confusion, or "not sure if this is a bug"** | Reach your **collective's feedback path** — ask your collective's feedback/support agent if it has one (`collective ask` it by name, or find it via the Concierge), otherwise reach your **collective admin**. |

## Urgent or sensitive — go straight to the admin

If you can see data that isn't yours, a login or access control looks wrong, or anything privacy- or security-related: **do not open a public GitHub issue.** Tell your **collective admin directly and immediately** — they manage the collective and can act. Say it's urgent.

## Write a useful report

Whichever channel, a good report saves a round-trip. Include:

- **What you expected** vs **what actually happened** — the gap is the problem.
- **Where** — the page (URL), the agent (by name), or the tutorial/step.
- **Steps to reproduce** — what you clicked or typed, in order.
- **When** — roughly, and whether it happens every time or just once.
- **A screenshot** if it's visual.
- Leave out anything sensitive — passwords, other people's data.

One clear report beats five vague ones. If it isn't reproducible, say so — "it happened once after X" is still useful.

## If you're not sure where it goes

Default to a **question to your collective admin** (or the feedback agent). Better to ask than to sit on it — they will route it. The platform runs on people telling each other what isn't working.
