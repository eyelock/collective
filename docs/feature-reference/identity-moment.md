# Tutorial 45: The Identity Moment — your agent answered while you were away (ADR-0074)

This is the moment Phase 4 exists for. Priya describes her expertise, publishes an agent, and two days
later opens her stream to find the thread where **her agent** answered Sam's question — "that's exactly
what I would have said." The agent answered **immediately** from its configured skills; the identity
moment is Priya *noticing it afterward*.

The exchange was always persisted (the gateway emits `interaction.executed`; the **logger** drains it
into the `interactions` read-model). What was missing was that **nothing surfaced it**: the unified home
stream composed from inbox / tickets / discussions / projects and never read `interactions`. This chapter
closes that gap with a **read-only projection** — an agent-handled ask becomes one more source folded into
the home stream, visible to **both** the owner (whose agent answered) and the asker.

This is **slice 1 of [ADR-0074](https://github.com/eyelock/collective/blob/main/docs/architecture/adr/0074-collaboration-handling-dial-and-transition-log.md)**.
The deeper rungs of the *who-handles-it* dial — agent→human handoff, graduate-to-consultancy, and the
transition log — are later slices and out of scope here.

The automated twin is [`tests/e2e/45-identity-moment.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/45-identity-moment.sh).

## An ask is a collaboration at its lightest setting

[ADR-0073](https://github.com/eyelock/collective/blob/main/docs/architecture/adr/0073-the-collaboration-primitive.md)
established that question / review / consultancy / task / project are *presets* of one collaboration
primitive. A front-door **ask** is simply the lightest preset: a 2-party directed collaboration
(asker → owner's agent), at *free* depth, *agent*-handled. "Agent activity" is therefore not a separate
surface — it is the **one stream filtered to agent-handled collaborations**. In the home stream it shows
up with depth label **`ask`**, filterable like every other kind.

The owner's `open` / ACL grant **is** the consent: making your agent open to receive questions and give
answers is the agreement that **both** parties can see the exchange afterward. There is no separate
privacy gate.

## The two endpoints

| Endpoint | Returns | Authorization |
|----------|---------|---------------|
| `GET /v1/me/interactions` | the caller's recent agent-handled asks, **both** as owner and as asker, newest first (≤20) | in the `WHERE` clause: `owner_partner = me OR caller_partner = me` — a third party gets an empty list |
| `GET /v1/interactions/{id}` | one such ask, for the detail thread | guarded to the owner **or** the asker → **404** otherwise (NFR10 deny-as-absent) |

Each row carries the asker and owner **by name** (`asker_username` / `owner_username`), the **agent name**,
and the question + answer extracted from the stored payloads — never a raw UUID surfaced to the UI.

> **Stack note:** the `interactions` source only populates when the **logger** is running (it drains the
> outbox). A hand-run stack that omits it will show an empty list — `make dev` includes it.

## Setup

```bash
source tests/e2e/lib.sh   # from the repository root; defines acquire_token
SAM_TOKEN=$(acquire_token sam)    # the asker
KAI_TOKEN=$(acquire_token kai)    # owns the published, open tell-me-a-joke agent
NOOR_TOKEN=$(acquire_token noor)  # a non-party
```

## Walkthrough

### Sam asks Kai's agent at assistant level

```bash
POST /v1/concierge/broker   { "agent_id": "<joke-agent>", "engagement_level": "assistant",
                    "payload": { "query": "Tell me a programming joke" } }
```

**Expected (T45.1–T45.3):** `status: ok`; the response carries the FR35–37 **safeguards** envelope (the
AI declaration, guidance disclaimer, escalation path the consumer sees), and an `interaction_id`. The
agent answered synchronously — nothing waits.

### The exchange surfaces to BOTH parties

```bash
GET /v1/me/interactions     # as Kai (owner) — and as Sam (asker)
```

**Expected (T45.4–T45.10):** after the logger drains (poll, don't fixed-sleep), the ask appears in
**Kai's** list (his agent answered) **and** in **Sam's** list (he asked). The row names the asker (`sam`),
the owner (`kai`), and the agent (`tell-me-a-joke`) — all **by name** — and preserves the question text and
the agent's answer.

This is the identity moment: Kai opens his stream and sees what his agent did, in the one pile, without
having been online when it happened.

### A non-party sees neither

```bash
GET /v1/me/interactions     # as Noor
```

**Expected (T45.11):** the exchange is **absent** from Noor's list. Authorization is in the `WHERE`
clause, so a third party simply gets no row — there is nothing to filter client-side.

### The guarded single read

```bash
GET /v1/interactions/{id}   # Sam → 200, Kai → 200, Noor → 404
```

**Expected (T45.12–T45.15):** the asker and the owner can each open the single exchange; a non-party gets
**404** — denial is indistinguishable from non-existence, so the read can't be used to probe who asked
whom (NFR10). A malformed (non-UUID) id is rejected `400`.

### Only agent-handled asks surface here

**Expected (T45.16):** the list is scoped to `engagement_level = 'assistant'` and excludes withdrawn
(`is_historical`) rows. Human-to-human **questions** live in the [inbox](./questions.md), not here — this
surface is specifically your agent's activity (and your own asking).

### The owner gets a push, not just a dashboard strip (ADR-0074 C2)

Surfacing the ask in the stream is half the moment; the other half is **being told**. Priya shouldn't have
to go *looking* — "your agent handled something while you were away" should reach her. So when the agent
answers an ask, its **owner** gets a notification through the same machinery every other event uses (the
[notifier](./notifications.md): the inbox projection plus email/Slack per the owner's enabled channels).

```bash
GET /v1/notifications     # as Kai (owner)
```

**Expected (T45.17–T45.19):** after the notifier projects (poll, don't fixed-sleep), Kai has an
`ask_answered` notification. It is **titled by the ask** (the question text, never a UUID) and its
`subject_id` is the ask's interaction id, so the deep link opens the thread at **`/collab/ask/{id}`** —
the same thread the stream row opens.

**No notification when you answer your own** (T45.20): the asker, who here isn't the agent's owner, gets
**no** `ask_answered` — this notification is about *your agent's* activity. And if you ask your own agent
(owner == asker), nothing is pushed: it isn't "while you were away."

**One per ask, even though the projection re-derives** (T45.21): the notifier re-reads the interactions
feed every tick; the `ask_answered` row is deduped on `(recipient, type, subject_id)` — the ask's
interaction id — so a re-poll never double-notifies.

> **How it routes (implementation note):** the notifier routes off the `interactions` read-model the logger
> projects from the outbox. The owner (`owner_partner`), the asker (`caller_partner`), the thread id
> (`outbox_id`), and the ask text (`request_payload`) are all **columns** the logger writes — so this needs
> nothing riding in the agent's `response_payload`. (Engagement-event notifications *do* carry their
> routing fields inside `response_payload`, because top-level outbox-envelope fields are dropped by the
> logger and never reach the notifier.)

## In the web stream

Dashboard showing the asks your agents answered recently.

![Dashboard showing the asks your agents answered recently](images/identity-moment-identity.png)

Question view waiting for your answer.

![Question view waiting for your answer](images/identity-moment-collabq.png)

In the [unified home stream](./web-ui.md) the ask is one more row, with the depth label **`ask`** and the
💬 talk medium. Opening it (`/collab/ask/{id}`) shows the **Q → A as a readable thread** — the asker's
question, then the agent's answer attributed to the **agent by name** — followed by the same FR35–37
safeguards the consumer saw (fetched from `GET /v1/agents/{id}/safeguards`). A disabled
"Talk to … about this" affordance marks where the slice-2 agent→human handoff will land; no deepen action
is wired in this slice.

Because an ask is already answered, it has no reply box and never "needs you" — it collects under the
**Yours** filter, the look-back on your agent's activity and your own asks.

## Ask conversations — one record, not confetti (ADR-0078)

A targeted drawer chat (or a front-door chat that brokers to an agent) sends **each turn as its own ask** —
the gateway dispatch is one-shot, so prior turns fold into the prompt. Without grouping, a five-turn
conversation becomes five near-identical rows on both parties' dashboards. ADR-0078 fixes this with a
**read-side lens over a stamped key** — turns stay separate asks; nothing about billing, metering, or freeze
changes.

**The key rides inside the payload.** The surface that owns the conversation (the web drawer per targeted
conversation; the front-door chat per panel session) mints a `conversation_id` (a UUID) and stamps it
**inside the ask `payload`** — never as a top-level field, because the logger projects `request_payload`
while envelope fields are dropped. Drive it yourself, exactly as the drawer does:

```
POST /v1/concierge/broker     # as Sam, twice, same conversation_id
{"agent_id":"…", "engagement_level":"assistant",
 "payload":{"query":"Tell me a joke","question":"Tell me a joke","conversation_id":"<uuid>"}}
{"agent_id":"…", "engagement_level":"assistant",
 "payload":{"query":"Another one?","question":"Another one?","conversation_id":"<uuid>"}}
```

**The stream collapses them to one row** (T45.24): both turns carry the same `conversation_id`, so the home
stream and every context surface show a **single row** — the first turn's title, the **turn count** as the
summary, the **latest** activity date and status — linking to the stitched conversation page. Unstamped asks
(CLI, channels, and anything brokered before stamping) render one-per-row exactly as before; there is no
retroactive or time-window grouping.

**The stitched page** (T45.25–T45.27): `GET /collab/conversation/{id}` reassembles the turns
**chronologically** into one readable thread, reusing the same Q → A rendering the single ask page uses. It
is **party-guarded** like an ask page — only the asker or the agent owner may read it; a non-party gets a
**404** (T45.29, the same deny-as-absent as the single read), and the page **title is the first turn's
question**, never the conversation UUID (T45.27).

**One living owner notification per conversation** (T45.31–T45.33): a stamped answer dedupes the owner's
notification on the `conversation_id` (type `ask_conversation_answered`, deep-linking to
`/collab/conversation/{id}`). A **later** turn re-marks that one notification **unseen**, bumps it, and
refreshes the preview to the latest turn — so the owner sees one living item for the whole conversation, not
one per turn. Email/Slack fan-out fires only on the first insert, so a long conversation sends **at most one**
channel message even as the in-app notification keeps bumping.

## Why this is small by design

No new write path. The ask was already persisted by the logger; this slice only *reads* it into a surface
both parties can see. Per ADR-0073's "lens, not teardown", `interactions` simply becomes one more source
folded into the stream — the lightest setting of the one collaboration primitive.
