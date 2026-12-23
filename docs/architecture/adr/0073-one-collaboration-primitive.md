# ADR-0073: One collaboration primitive — engagements, projects, and tickets are presets

**Status:** Accepted
**Implementation:** Partial — the unifying *collaboration* lens shipped: the `/collab` surface (detail view + `ask`/`consultancy`/`conversation`/`discussion` sub-types), transition log via ADR-0074 (`20260603174337`, handling dial), conversation lens via ADR-0078. Outstanding: folding tasks/tickets/projects in as presets of the same primitive (they remain separate surfaces).
**Date:** 2026-06-02
**Revises:** ADR-0072 §5 (the "Deliverable = paid tier" framing)
**Relates:** ADR-0044 (consultancy), ADR-0045 (projects), ADR-0066 (spine-and-adapter), ADR-0072 (unify tasks & tickets)

## Context

Two families that both model "a unit of work / conversation" grew up at different
times and were never reconciled — and they collide in the UI:

- the **engagement spectrum** (`probe → assistant → question → review → consultancy`) —
  the relational core from the PRD;
- the **spine domains** (Discuss/Forums, Tasks/Tickets, Store/Skills — ADR-0066) — the
  abstraction for working *through* and *with* external systems.

The dashboard presents both as flat, mutually-exclusive lists ("Waiting for you" vs
"My tasks"; "Tasks", "Forums" as separate top-level destinations). They read as
redundant because they are **slices of the same underlying material** — but the model
never said so. The load-bearing symptom: you can never see *"my engagement with Priya"*
as one coherent object that holds its conversation, its two tasks, and its draft. Only
the shredded pieces exist, scattered across Inbox / Tasks / Forums.

This ADR records the model that dissolves the collision. It is a **unifying lens over
the existing data model — not a migration.** No tables are ripped up.

## Decision

### 1. There is one primitive — a *collaboration* — with two dials and a payload

- **parties:** `2` (directed, *from → to*) ↔ `N` (membership). Reflexive (`from = to`)
  is valid — that is a self-task ("call the caterer").
- **depth:** `free / best-effort` ↔ `paid / backed` — the engagement spectrum.
- **payload:** the spine material it holds (Discuss / Tasks / Store), a *mix* that grows
  as the collaboration deepens.
- **delivery state:** a **second, independent axis** — `draft → … → accepted/delivered`.
  (Depth and delivery-state are two axes, not one.)

Today's tables are **settings of this one machine** — `presets`, not separate primitives:

| Preset | parties | depth | payload |
|---|---|---|---|
| probe / assistant | 2 (often reflexive) | shallow | ~none |
| question | 2 directed | low | a short conversation |
| review | 2 directed | mid | conversation (+ can spawn tasks) |
| consultancy | 2 directed | **paid / backed** | conversation + tasks + deliverable |
| project | **N-party** | free | tasks + discussions + stores |
| standalone ticket | reflexive (`from = to`) | shallow | one task |

The two extremes nearly touch: **a consultancy is a 2-party priced project; a project is
an N-party free consultancy.** What separates them is only the two dials — *parties* and
*depth*. Everything else they already share (a name, a status lifecycle, collected
material).

### 2. A deliverable is a *state*, not a tier (revises ADR-0072 §5)

Every collaboration is a **deliverable-in-the-making**; "accepted/delivered" is a state
on the delivery axis. A consultancy is the heavy *backing* some deliverables earn — it is
not what *creates* a deliverable. (ADR-0072 §5 said a deliverable is born when a
relationship moves to a consultancy; that was a special case of this more general truth.)
The deliverable is the **whole coherent bundle** (the project), not the single
file/link the retired `project_deliverables` stub modelled.

### 3. The spine is the *payload*, not a peer of the spectrum

Discuss / Tasks / Store are the **materials a collaboration is made of** — plural and
simultaneous — not kinds of collaboration. They may remain top-level **entry points** in
the UI as a human convenience, but conceptually they are lenses/contents, not separate
primitives.

### 4. The UI is *contexts over one stream*, not separate destinations

You navigate by opening a **context** — the scope you step into: a person (Priya), a
deliverable/project (the renovation), or yourself. Inside a context, its collaborations are
laid out; you never navigate by *type*. (**Context** is the user-facing word for what we'd
otherwise call a "lens" — it beats "lens," which no user would say.)

Cross-cutting **filters** — by medium, by depth, "directed at me" — operate *within or
across* contexts; they are not contexts themselves. "My tasks" and "Waiting for you" are
just two filters on one pile. Opening a context shows
everything about it, without having to know *what type* a thing is to find it.

### 5. The primitive is named *Collaboration* — internally only

The umbrella primitive is called a **collaboration** in the model and the code. The **UI
never surfaces that word.** No single user-facing term survives the full range (a private
reminder ↔ a paid multi-party deliverable): "collaboration" breaks at the solo end, "activity"
breaks at the project/consultancy end. So the surface always speaks in **context** — *a
task*, *a project*, *"your work with Priya"* — while one model sits underneath. This is also
why "collaboration" being already spent at the surface (ADR-0045 "collaboration projects")
is harmless: it stays an internal name.

## What this explicitly does NOT change

- **The data model stays.** `interactions`, `review_threads`, `consultancy_engagements`,
  `projects`, `tickets`, `forums` all remain. This is a unifying lens, not a teardown.
- **The PRD core stays.** The engagement spectrum is still *the* core; this only names how
  the spine relates to it (it is the payload), and corrects one framing (§5).
- **ADR-0072's consolidation stands.** Collapsing two task tables into one clean task
  primitive is exactly the kind of payload this model wants. It cleared the wood so this
  conversation could happen.

## Consequences

- **The cooperative character of the product shows.** Centering relationships — people become
  the primary thing you navigate by, and a context shows what someone has been up to *publicly*
  right beside your shared work — surfaces the community that siloed task/ticket/forum lists
  bury.
- The dashboard becomes one filterable stream, not N parallel cards.
- A collaboration becomes the coherent object you *open* (conversation + tasks + docs
  together) — the "engagement with Priya" object that does not exist today.
- "Deliverable" finally has a job; the orphan stub is correctly retired.
- A naming reconciliation is forced ("engagement" currently wears three hats).

## Open threads (not yet decided — the remaining pulls)

1. **Naming — RESOLVED (§5):** the primitive is *collaboration*, internal only; the UI
   uses contextual labels. Still loosely open: whether "project"/"deliverable" are the
   right *user-facing* labels for those presets, and untangling the three meanings of
   "engagement" (level / thread / `project_engagements` "Assignments" container).
2. **Context set + home.** Which contexts (person / deliverable / self), which
   cross-cutting filters (medium / depth / "directed at me"), and which context is home?
3. **Delivery-state lifecycle.** Define the states on axis 2 (`draft → … → accepted`).
4. **Broadcast / N = collective.** A public forum post (to = everyone) — covered by the
   N-party dial, or a distinct "publication"?
5. **Nesting.** Does a collaboration contain sub-collaborations (a consultancy spawning
   tasks that are themselves mini-collaborations)?

## The bar — MET (2026-06-02)

The bar was: draw a handful of **real screens** and have the UI be intuitive. Three wireframes
were sketched and validated, recorded here as the design intent.

### Screen 1 — Home (default context: everything directed at you)

Replaces the redundant "Waiting for you" + "My tasks" cards with one filterable stream.
A question, review, consultancy, agent-task and self-task all appear as rows, distinguished
by *from* / *label* / *medium* / *depth* / *state* — never split into type-lists.

```
Home · everything directed at you
[ Needs you ✓ ]  [ Waiting on others ]  [ Yours ]
medium: 💬 talk  ☑ tasks  📄 docs        depth: any ▾
─────────────────────────────────────────────────────────────
● Priya           Renovation timeline   💬☑📄  review      your move
● Acme Corp       Q3 advisory           ☑📄   consultancy your move (£, SLA 4h)
● onboarding-guide Draft the timeline   ☑     task        in progress (your agent)
● you             Call the caterer      ☑     task        draft·todo (self)
─────────────────────────────────────────────────────────────
Open a context →  Priya · Acme · Renovation · Sam · #renovation …
```

### Screen 2 — A context, opened (Priya)

The coherent *"engagement with Priya"* object that does not exist today: her public side
plus every collaboration between you, each summarising its payload.

```
← Home          Priya Okonkwo                 [ Start something ▾ ]
Renovation client · 3 collaborations
Publicly:  published agent “Event Photos” · active in #renovation
Between you & Priya
  ▸ Renovation timeline   review · 💬☑📄 · your move · 2 tasks, 1 draft
  ▸ Catering spec           3 questions · 💬 · resolved
  ▸ Q3 advisory           consultancy (proposed) · £ · pending
within Priya:  💬 talk  ☑ tasks  📄 docs  open ▾
```

### Screen 3 — One collaboration, opened

The spine payload (conversation + tasks + docs) in a single view. The two dials live as
buttons in the header (depth: review→consultancy; delivery-state: draft→delivered);
external sync sits quietly at the foot.

```
← Priya     Renovation timeline
kai ⇄ Priya · review · in progress · → deliverable (draft)
[ Propose as consultancy ]  [ Mark delivered ]   [ + task ] [ + doc ]
💬 Conversation   Priya “pull the clear-out forward?” · kai “yes if van booked”
☑ Tasks          ☑ Confirm skip (onboarding-guide, done) · ☐ Re-sequence set-up (Priya)
📄 Docs          📄 Renovation timeline v2 (draft) → the deliverable
⤴ synced: GitHub #142 · Slack #renovation
```

These three are the design north star for the UI work that follows.

## Rollout

The model is implemented as the real IA — a read-only-spine-but-fully-CRUD web tier over
existing endpoints (no schema/backend change). Decisions taken during rollout:

- **Names, never UUIDs (standing rule).** A request-scoped resolver turns every id → name;
  every picker is a name dropdown; no UUID is shown or typed anywhere.
- **All description/body/scope fields are multi-line rich-text** (`textarea data-mention` +
  `{{markdown}}`); single-line description inputs are banned.
- **One front door.** Home is `/`; navigation is by **Context** (`/people/{handle}`) and the
  self view **`/me`** (profile/agents/presence — not "you & you"). `/c/` is gone.
- **Remove, don't deprecate.** The superseded pages were deleted outright (old Dashboard,
  `/inbox`, `/reviews`, `/consultancy`, `/projects` list+new, old `/tickets`) — no dual paths.
- **Never drop CRUD.** "Start something" creates task / question / review / consultancy /
  project / discussion (context-aware); collaborations support reply + resolve/status/promote/
  close. Project **member/agent admission** has no new-IA home yet, so the project *detail*
  page is intentionally KEPT until it does (CRUD preserved, not dropped).

- **Tasks spawn from collaborations (the deferred "spawn-from-review").** A task is a gateway
  ticket (ADR-0072). Beyond `project_id` (the Project link), tickets now carry a polymorphic
  **`source_kind` + `source_id`** — kind ∈ {review, consultancy, discussion}, id = that thread's
  UUID. It's a deliberate kind+id reference, *not* one FK, because the sources live in different
  tables (`review_threads` / `consultancy_engagements` / `discussions`). An opened review /
  consultancy / discussion shows an **"Add task"** form (rich-text body, name-picker assignee,
  the standard convention) that POSTs `/collab/{kind}/{id}/task` → `POST /v1/tickets` with the
  source set; that collaboration's Tasks list reads `GET /v1/tickets?source_kind=&source_id=`.
  Migration `20260602180619` is additive: two nullable columns, a CHECK on the kind vocab, a
  both-or-neither pair CHECK, and a partial index for the lookup. This is the **only** schema
  touch ADR-0073 makes — consistent with "a lens, not a teardown": one narrow link, no new
  collaboration table. Projects keep `project_id`; questions are agent-answered (no add-task).

**Remaining follow-ups (not yet done):** a new-IA home for project member/agent management
(and kill its last raw-UUID input); wiring question *answers* (currently agent-answered, the
reply box is labelled not active); the Docs/Deliverables story; delivery-state lifecycle;
broadcast/publication; and whether Forums/Agents/Skills themselves become contexts.
