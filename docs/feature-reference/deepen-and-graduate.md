# Tutorial 46: Deepen and graduate — when the answer isn't enough (ADR-0074)

In [chapter 45](./identity-moment.md) Sam asked Kai's agent and got an answer immediately — the lightest
rung of a collaboration: 2-party, *free*, *agent*-handled. This chapter is what happens when that answer
**isn't enough**. Sam reads it, isn't sure, and **continues it with the human**. The same collaboration
*deepens in place*: the agent hands off to Kai, and the thread can **graduate to a paid consultancy**.

The key idea from [ADR-0074](https://github.com/eyelock/collective/blob/main/docs/architecture/adr/0074-collaboration-handling-dial-and-transition-log.md):
a collaboration is **one object whose dials turn over its life** — it does **not** spawn linked children.
The existing engagement flows **are** these transitions. A human answering is an *agent → human* handoff;
the consultancy propose → accept is a *free → paid* transition. And every dial-change is recorded as an
ordered fact in the **transition log** — the spine billing and recognition hang off: the agent's rung is
free, the human's paid rung bills **from the transition mark forward**, and the AI → human handoff is an
auditable fact (FR35–37).

This is **slices 2–3 of ADR-0074**. The automated twin is
[`tests/e2e/46-deepen-and-graduate.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/46-deepen-and-graduate.sh).

## The third dial: who-handles-it

ADR-0073 gave the collaboration two dials — **depth** (free ↔ paid) and **parties** (2 ↔ N). ADR-0074 adds
a third: **who is currently handling it** — the owner's *agent*, or the owner (a *human*). An **ask** is the
lightest setting on all three. Turning the *who-handles-it* dial from agent to human is the **handoff**;
turning the *depth* dial from free to paid is the **graduation**.

| Rung | The dial setting | The substrate it lives on |
|------|------------------|---------------------------|
| **ask** | 2-party · free · **agent**-handled | the `interactions` read-model (chapter 45) |
| **review** | 2-party · free · **human**-handled | a review thread (ADR-0021) |
| **consultancy** | 2-party · **paid** · human-handled | a consultancy engagement (ADR-0044) |

The rungs aren't rebuilt — the **linkage** (a `source_kind`/`source_id` pair, the established tickets
pattern) and the **transition log** stitch them into one collaboration. Lens, not teardown.

## The transition log

Every dial-change is one row: `{ from → to, dial, from_value → to_value, actor, when }`. The read is
party-guarded — you must be a party to the rung you ask about, or you get an **empty list** (deny-as-absent,
so the read can't probe whether two other people have a chain).

```bash
GET /v1/collab/{kind}/{id}/transitions   # edges touching this rung, oldest-first
```

## Setup

```bash
source tests/e2e/lib.sh   # from the repository root; defines acquire_token
SAM_TOKEN=$(acquire_token sam)    # the asker / client
KAI_TOKEN=$(acquire_token kai)    # owns the agent — the human who steps in / provides
NOOR_TOKEN=$(acquire_token noor)  # a non-party
```

## Walkthrough

Open review with Resolve and Propose a consultancy from this thread.

![Open review with Resolve and Propose a consultancy from this thread](images/deepen-and-graduate-collabr.png)

Consultancy proposal prefilled from a review thread.

![Consultancy proposal prefilled from a review thread](images/deepen-and-graduate-consprop.png)

### Sam asks — then continues with the human

Sam asks Kai's agent (the lightest rung; chapter 45), reads the answer, and isn't sure. He **continues it
with Kai** — that opens a **review** on the same agent, linked back to the ask:

```bash
POST /v1/interactions  { "agent_id": "<joke-agent>", "engagement_level": "review",
                     "payload": { "topic": "Seating plan follow-up",
                                  "text": "I'm not sure this covers aisle widths.",
                                  "source_kind": "ask", "source_id": "<interaction_id>" } }
```

In the web UI this is the **"Continue this with Kai"** box on the ask detail, with a rich-text message. The
opening turn pre-seeds the quoted Q → A so Kai has the context his agent gave, followed by Sam's new message.

**Expected (T46.3–T46.6):**
- The review opens; its **target is the other party** — resolved from the ask, not the payload, so neither
  side can redirect the thread at someone else.
- The gateway verifies the caller **is a party to the ask** (its asker or its owner): anyone else gets a
  **404** (deny-as-absent, T46.4).
- A **handler transition** is recorded: `ask → review`, dial `handler`, `agent → human`, actor = Sam.

### The owner can step in from the other side (T46.8b–T46.8d)

The dial turns from either end. When Kai reads what his agent answered and wants to follow up personally,
his side of the ask detail shows the step-in box — **"Want to follow up personally? Sam asked your agent —
step in and continue it with them directly."** The same source-linked review-open, mirrored: the review's
**target is Sam** (the asker), and the handler transition attributes the turn to **Kai** as the actor. One
ask, two parties, either may make it human.

### The dial turned — the deepest rung represents the chain

```bash
GET /v1/me/interactions          # Sam — the ask is now ABSENT
GET /v1/collab/ask/<id>/transitions   # …but it still names the review it became
```

**Expected (T46.7–T46.8):** the superseded ask is **hidden** from the stream-backing read — the review is
the one row that now carries the collaboration ("one object, dials turned"). The ask is still *openable*,
and its detail shows a **"↪ Continued with Kai →"** forward link.

### Graduate to a paid consultancy

Kai (the agent owner / provider) **proposes a consultancy from the thread**, carrying the review source:

```bash
POST /v1/interactions  { "agent_id": "<joke-agent>", "engagement_level": "consultancy",
                     "payload": { "client_partner": "<sam>", "topic": "Seating plan advisory",
                                  "scope": "Full layout + capacity check",
                                  "source_kind": "review", "source_id": "<thread_id>" } }
```

In the web UI this is the **"Propose a consultancy from this thread"** action on the review detail — it
pre-fills the existing propose form with the chain's agent, the asker as client, the topic, and the source
linkage.

**Expected (T46.9–T46.10):** the engagement is proposed — but **propose records no transition**. Propose is
visible *intent* on the engagement row itself; **accept is the boundary** (the log stays = facts that
*changed* the dial).

Sam **accepts**:

```bash
POST /v1/consultancies/<id>/accept
```

**Expected (T46.11–T46.12):** accept records the **depth transition**: `review → consultancy`, dial `depth`,
`free → paid`, actor = Sam. It is written **exactly once** — re-accepting does not double-write (idempotent
on the already-logged edge).

### The chain reads back from every rung

```bash
GET /v1/collab/review/<id>/transitions       # BOTH edges: handler in, depth out
GET /v1/collab/consultancy/<id>/transitions  # the depth edge, naming the review
```

**Expected (T46.13–T46.15):** the review rung sees the **2-edge chain**; the consultancy rung names the
review it graduated from; the depth edge attributes the dial to the **accepter** (a partner). The consultancy
detail renders the full lineage — *"started as an ask the agent answered → continued with Kai as a review →
accepted as a consultancy — billing from here."*

### A non-party sees nothing; the superseded rung leaves the stream

**Expected (T46.16–T46.17):** Noor (a non-party) gets an **empty** transitions list for the review. And the
graduated review is **hidden** from Kai's stream inbox — the consultancy is the rung that now carries the
collaboration.

## Why this matters

The transition log is the single answer to **who gets paid, who gets credit, and when did a human take over
from the AI**. The agent's rung is free; the human's (here, Kai's) paid rung bills from the transition mark
forward; credit attributes to whoever handled each phase; and the AI → human handoff is a recorded fact, not
an assumption — which strengthens the consumer-safeguards story (FR35–37). ADR-0073's "presets are
dial-settings" becomes literally true: the transitions *between* presets are first-class, on one object.

## Out of scope

The parties dial (2 → N), transition notifications, and billing *consumption* of the log are later slices.
The log is **written** here; billing reads it next.
