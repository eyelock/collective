# ADR-0074: The handling dial + transition log — agent asks are collaborations

**Status:** Accepted
**Implementation:** Implemented — slices 1–3 (PRs #126/#127): identity moment, handoff, graduate-at-accept, transition log, lineage. Owner step-in pulled forward, because owners need to act on their agent's answers. Phase-5 **C2** added the owner *push* (the other half of the identity moment): when a member's published agent answers an ask, the owner gets an `ask_answered` notification through the existing notifier (inbox + channels), deduped on the ask's interaction id, deep-linking to `/collab/ask/{id}`. It routes off projected `interactions` columns (owner / caller / outbox_id / agent_name / request_payload) — nothing rides in the agent `response_payload`. The platform front-door masks (`concierge` / `onboarding-guide`, §ADR-0058) are deliberately excluded so a front-door owner isn't notified on every member chat. Phase-5 **C1** (ADR-0078) added the conversation lens on top: a multi-turn drawer/front-door conversation, stamped with a shared `conversation_id` inside the ask payload, collapses to one stream row, stitches at `/collab/conversation/{id}`, and the C2 owner notification dedupes on the conversation (`ask_conversation_answered`, one living item bumped by later turns) — turns stay separate asks (lens-at-read; thread-at-write deferred). Phase-5 **C4** completed API-tier freeze enforcement (PR #135 + this PR): review turns and ticket-creates on superseded rungs were guarded first; this PR closes the remaining verb class — re-opening a review from a superseded ask and re-proposing a consultancy from a superseded review both now return 409 at the gateway, matching what the web tier already hides (PR #130). All write verbs that can target a rung are now guarded. Later rungs (parties dial, transition notifications, billing consumption of the log) unscheduled.
**Date:** 2026-06-03
**Builds on:** ADR-0073 (one collaboration primitive)
**Relates to:** ADR-0044 (consultancy engagement level), ADR-0058 (persistent Concierge / the identity moment), ADR-0049 (associate cost attribution), ADR-0052 (consultancy SLA), FR35–37 (consumer safeguards)
**Supersedes:** —
**Superseded by:** —

## Context

The Phase-4 exit signal is one moment: Priya describes her expertise, publishes an agent, and two days
later reads the thread where *her agent* answered Sam's question about tomato leaves — "that's exactly what I
would have said."

End-to-end testing showed the agent answers
**well and immediately** from its configured skills — but the **owner never sees it**. A front-door
"Ask this agent" is an `assistant`-level interaction. It lands in the `interactions` read-model (the
logger drains `interaction.executed` from the outbox into it), but it is **surfaced nowhere**: the
unified home stream (`streamForMe`, ADR-0073) is composed from inbox / tickets / discussions / projects
and never reads `interactions`. So the identity moment — the entire reason Phase 4 exists — does not land.

Two framings hardened this into a model decision, not a one-off fix:

1. **"Agent activity" is not a separate surface — it IS a collaboration**, just one configured to be
   handled by an agent at first. ADR-0073 already says question / review / consultancy / task / project
   are *presets* of one primitive. An agent ask is simply its lightest preset.
2. **The casual ask must be able to deepen.** If Sam gets the answer and isn't sure, that same
   relationship dials up — talk it through, and maybe graduate to a paid consultancy. And we must be able
   to say **where** it deepened and **who/what** deepened it: that boundary is what separates "the agent's
   free answer" from "Priya's paid consultancy" for **who gets paid** and **who gets credit**, and it
   records **when a human took over from the AI** (an FR35–37 concern).

## Decision

### 1. A third dial: *who-handles-it* (agent ↔ human)

ADR-0073 gave the collaboration two dials — **depth** (free ↔ paid) and **parties** (2 ↔ N, directed).
Add a third: **who is currently handling it** — the owner's *agent*, or the owner (a *human*). An **ask**
is the lightest setting on all three: a 2-party *directed* collaboration (asker → owner's agent), at
*free* depth, *agent*-handled. The agent answers synchronously from its system prompt + configured
skills; "two days later" is Priya *noticing*, not the agent waiting.

### 2. Agent asks are collaborations; "agent activity" is a lens

A front-door assistant interaction is a collaboration at the lightest setting. It is **persisted**
(already, in `interactions`) and **visible to both parties** — the owner's `open` / ACL grant **is** the
consent (no separate privacy gate; making your agent open to receive questions and give answers is the
agreement that both of you can see the exchange). "Agent activity" is therefore the **one stream filtered
to agent-handled collaborations**, never a parallel feed.

### 3. Deepen in place

A collaboration is **one object** whose dials turn over its life; it does **not** spawn linked children.
The existing engagement flows **are** these transitions: a human answering is an *agent → human* handoff;
the consultancy propose → accept (ADR-0044) is a *free → paid* transition; bringing others in is *2 → N*.
Question / review / consultancy stay presets = dial-settings, now reachable by turning dials on one object.

### 4. The transition log is the spine

Every dial-change is recorded as an ordered event on the collaboration:
`{ at, dial, from → to, actor_kind (partner | agent | system), actor_id, reason }` — the same shape as
the ACL change-history we already keep, just on the collaboration. **Each transition is a phase boundary.**
Billing and recognition read straight off the log: the agent's rung is free; the owner's paid rung bills
**from the transition mark forward** (ADR-0049/0052); credit attributes to whoever/whatever handled each
phase; and the AI → human handoff is an auditable fact (FR35–37). The transition log is the single source
both billing and recognition hang off.

### 5. Surface by projection, not rebuild

Per ADR-0073's "lens, not teardown": the web read tier composes the unified stream from existing
projections. This ADR adds **`interactions` (agent-handled asks) as one more source folded into
`streamForMe`**, tagged at the lightest setting, both-party-visible, openable as a readable Q → A. The ask
itself needs **no new write path** (the logger already projects it). The **transition log** is the one new
piece of persisted state — and it is additive: it records transitions that already happen through the
engagement flows. Delivery is sliced (the identity-moment plan): the first slice closes
only the P0 (surface agent-handled asks to both parties); the handoff / graduate rungs and the
transition-log schema follow.

## Consequences

- **The identity moment lands.** Priya sees what her agent did, in the one stream; Sam gains a persistent
  record of what he asked (today it lives only in his ephemeral drawer session).
- **The free → paid boundary becomes explicit and auditable.** The transition log is the single answer to
  "who gets paid, who gets credit, and when did a human take over from the AI" — which also strengthens
  the safeguards story (the AI-vs-human handoff is a recorded fact, not an assumption).
- **ADR-0073's "presets are dial-settings" becomes literally true** — the transitions *between* presets
  are first-class, on one object.
- **Cost / dependencies.** The transition log is new persisted state and a new read; the `interactions`
  source only populates when the **logger** (outbox projector) is running — it must be part of any stack
  that expects the stream to show agent activity. The first slice deliberately defers the handoff /
  graduate transitions and the transition-log schema, so the P0 can land on read-only projection alone.
