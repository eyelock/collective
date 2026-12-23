# Tutorial — Capture from Use (transcript → skill)

**E2E:** _none (UI-driven, metered LLM flow — exercised manually)_
**ADR:** [0158](../architecture/adr/0158-capture-from-use-transcript-to-skill.md), builds on [0133](../architecture/adr/0133-skills-ide-medallion-grades-and-marketplace.md), [0140](../architecture/adr/0140-silver-grade-on-demand-eval-loop.md), [0058](../architecture/adr/0058-persistent-concierge-web-integration.md)

---

## What this covers

The **capture** half of the Skills IDE loop. Authoring (Bronze/Silver/Gold, the
editor) is where a Partner sits down to *write* a skill. Capture is the opposite
motion: a Partner just solved something in a live **Concierge** conversation and
wants to keep the know-how before it evaporates — without leaving the flow to
hand-write a skill.

From the Concierge transcript menu, **"Turn this into a skill…"** opens a small
capture form with two modes:

1. **Create a new skill** — an LLM distils the whole conversation into a fresh
   `SKILL.md` (frontmatter + body), written as reusable instruction to a future
   agent, not a transcript of who said what.
2. **Add a correction to an existing skill** — an LLM drafts a *short* gotcha /
   correction snippet for a skill the Partner already owns, appended to its body.

The drafting is a **real, metered model call** — the same billing path as the
Silver eval-suggest assist. Nothing the model drafts is saved automatically.

---

## How it runs

| Property | Choice (ADR-0158) |
|---|---|
| **Trigger** | The Concierge transcript kebab menu → "Turn this into a skill…". The transcript is read **server-side from the session's Concierge turns** (ADR-0058), so a plain navigation keeps it. |
| **Draft call** | `POST /v1/skills/draft-from-transcript` on the gateway — modelled on eval-suggest (resolve the caller's LLM → invoke → emit usage). **Persists nothing.** Returns `{"content": …}`. |
| **Cost** | **Partner-billed** via the normal ADR-0119 resolution. Metered as a `source=eval` `llm.usage` event with **`eval_kind="capture"`**, so capture spend is queryable per-skill/per-collective on the existing eval axis — no new source, no migration. |
| **New mode** | Web parses the drafted `SKILL.md`, creates the skill via the existing workspace skill-create endpoint, and redirects to its editor — the same create-and-redirect the external-import flow uses. |
| **Append mode** | Web reads the skill's current body, appends the draft, and lands the Partner in the editor with the result **pre-loaded, unsaved**. They review and click **Save** — an LLM edit to existing content is never silently persisted. |

---

## Walkthrough

Concierge drawer with a question and its reply.

![Concierge drawer with a question and its reply](images/capture-from-use-drawer-chat.png)

Turn this into a skill page showing the Concierge transcript and draft options.

![Turn this into a skill page showing the Concierge transcript and draft options](images/capture-from-use-capture2.png)

1. Open the **Concierge** drawer and have a real exchange (e.g. "how do I rotate
   a workspace key?" → the Concierge answers).
2. Open the transcript **⋯** menu → **Turn this into a skill…**.
3. Pick a **workspace** you can author in.
4. Choose a mode:
   - **Create a new skill** → click **Draft it**. The model writes a `SKILL.md`;
     you land in the skill editor on the **Contents** tab with the draft loaded,
     ready to refine, grade, and save.
   - **Add a correction to an existing skill** → pick the skill, click **Draft
     it**. You land in *that* skill's editor with the appended body loaded and a
     banner reminding you it's **unsaved** — review the addition and click **Save**
     to keep it.

> **Why append never auto-saves:** a new skill has no prior state to damage, but
> an append mutates content you already authored (and may have graded or
> attached). An LLM-drafted change to your existing work is always presented for
> review, never PUT silently. If you navigate away without saving, the draft is
> discarded.

---

## What's next

Capture closes the authoring↔capture loop ADR-0133 describes: know-how that
surfaces in a conversation becomes a durable, gradable skill in a couple of
clicks. A freshly captured skill starts **Ungraded** — run [Bronze](./bronze-smoke-run.md)
to grade it, add [Silver](./silver-evals.md) evals (a captured skill "benefits
from" the eval-suggest assist), and it can be published to the
[marketplace](./skill-marketplace.md) like any other.
