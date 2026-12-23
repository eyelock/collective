# ADR-0072: Unify Tasks and Tickets — one draft→promote item; Project as an optional grouping

**Status:** Accepted
**Implementation:** Implemented
**Date:** 2026-06-01
**Partially supersedes:** ADR-0045 (the `project_tasks` and `project_deliverables` parts)

## Context

Two domains shipped that both model "a unit of work," and they were never reconciled:

- **ADR-0045** (collaboration projects, registry) created `project_tasks` (`todo|in_progress|blocked|done`,
  assignable to a partner *or* an agent — FR49) and `project_deliverables`.
- **ADR-0066** (spine-and-adapter, gateway) created the **Tasks/Track** spine: `tickets`
  (`open|in_progress|closed`, externally syncable to GitHub Issues / JIRA), with **projects as the
  container** (§2.5).

The result is two disconnected tables that both carry `project_id` but never link. Adding a project
**Task** never shows up on the `/tickets` page (even filtered to the project); the two are owned by
different services and queried by different paths. The UI names them "Tasks" and "Tickets," which
makes them read as the same thing — because conceptually they *are*.

The three spine domains (ADR-0066) each have one native implementation plus external adapters:

| Domain | Native spine | External adapters |
|---|---|---|
| Discussion | Forums | Slack, Email, GitHub Discussions |
| **Tasks** | **Tickets** | GitHub Issues, JIRA |
| Store | Skills *(deferred)* | Wiki / Confluence / Drive *(later)* |

A "task" and a "ticket" are the **same Tasks-domain item**. `project_tasks` is a second, accidental
implementation of it.

## Decision

### 1. One Tasks item with a draft → promote lifecycle (Model B: two independent axes)

Collapse `project_tasks` and `tickets` into a single Tasks-domain item (the `tickets` table, the
gateway-owned Track spine). Inspired by GitHub Projects' *draft issue → issue* model. We adopt
**Model B**: a task carries **two independent axes**, not one combined "promoted/bound" state:

- **committed? (lifecycle)** — `draft` vs `ticket`. A task is *born* **draft**: lightweight,
  uncommitted quick-capture, native-only, stands on its own, and shows a **draft badge** in the UI.
  An explicit **Promote** (`POST /v1/tickets/{id}/promote`) commits it to a full **ticket**. The
  promote endpoint is idempotent — promoting an already-promoted ticket is a no-op.
- **bound? (external binding)** — whether the task is wired to GitHub Issues / JIRA. This is a
  **separate axis** owned by the binding mechanics (ADR-0070), not a lifecycle value. Binding
  **requires** `lifecycle='ticket'`, so creating a binding on a draft **auto-promotes** it first
  (the gateway promotes-then-binds atomically); a task already at `lifecycle='ticket'` is not
  re-promoted.

So the matrix is: `draft` (uncommitted, never bound) → `ticket` (committed, optionally bound) →
`ticket` + bound. The earlier conflation of "promoted" and "bound" is resolved: *promote* changes
the lifecycle axis; *bind* changes the binding axis (and only nudges lifecycle as a precondition).

Lifecycle is a column: `lifecycle TEXT NOT NULL DEFAULT 'draft' CHECK (lifecycle IN ('draft','ticket'))`.
`DEFAULT 'draft'` governs **new quick-capture only** — see Migration for how existing rows are seeded.

### 2. Tasks are project-optional

`tickets.project_id` becomes **nullable**. A task can be created standalone (no project) and **moved
into / out of** a project later. A Project is an *optional grouping*, not a required container.

### 3. Assignment + reconciled status (absorbed from `project_tasks`)

`tickets` gains:

```sql
ALTER TABLE tickets
  ADD COLUMN assignee_partner UUID REFERENCES partners(id),
  ADD COLUMN assignee_agent   UUID REFERENCES agents(id),
  ADD COLUMN lifecycle        TEXT NOT NULL DEFAULT 'draft'
                              CHECK (lifecycle IN ('draft','ticket')),
  ALTER COLUMN project_id DROP NOT NULL,
  ADD CONSTRAINT tickets_one_assignee CHECK (assignee_partner IS NULL OR assignee_agent IS NULL);
```

Reconciled status set: **`todo | in_progress | blocked | done`** (the richer `project_tasks` set;
supersedes tickets' `open|in_progress|closed`). Adapter-raw status continues to live in
`external_status` (ADR-0066 §2.6); inbound sync maps `open↔todo`, `closed↔done`.

### 4. Project = optional grouping + Track-binding anchor

The Project record, its members, and its present agents (ADR-0045) **stay**. A Project groups tasks
(tickets with `project_id` = it) and is the natural anchor for a **project-level Track binding** —
bind the project once, its tickets flow to a GitHub repo / JIRA project (ADR-0070), the Tasks analog
of binding a Forum to a Slack channel. **Per-ticket** binding remains available for a one-off
standalone task.

### 5. Deliverables leave the project model

`project_deliverables` is **retired** from the project domain. A formal **Deliverable** — an *agreed,
accepted* output — is a property of the **paid tier**: it exists when a relationship moves from
best-efforts (assistant/question/review) to a **consultancy engagement** (ADR-0044). As a produced
*artifact* it belongs to the **Store** domain (ADR-0066, deferred). Deliverables are therefore
deferred to a future ADR in the Consultancy/Store space; the project UI drops its Deliverables
section.

### 6. Naming

The domain is **Tasks**; **Tickets** is its native spine (the peer of Forums for Discussion). The UI
surfaces everything as **Tasks**, with a *draft* badge before promotion; "ticket" is the
internal/**committed** form (lifecycle axis). Binding is a separate, orthogonal status — a committed
ticket may or may not be bound (§1). The standalone `/tickets` page becomes a **Tasks** list with an
*optional* project filter (including "no project").

## Migration

Implemented in `tools/migrate/migrations/20260601212844_unify_tasks_tickets.sql`.

1. Add the columns in §3; make `project_id` nullable; widen/reconcile the status `CHECK` (remap
   existing tickets `open→todo`, `closed→done` *before* swapping the constraint so they stay valid).
2. **Seed `lifecycle` to `'ticket'` for every pre-existing row, not `'draft'`.** This diverges
   deliberately from the column DEFAULT: existing `tickets` and migrated `project_tasks` are *real,
   committed work* — badging them as drafts would misrepresent them. `DEFAULT 'draft'` is reserved
   for **new quick-capture** from here on. Concretely: set `lifecycle='ticket'` on all existing
   tickets, then migrate every `project_tasks` row → `tickets` (title, `description→body`, status,
   assignee, `project_id`, `created_by`) **as `lifecycle='ticket'`**.
3. Drop `project_tasks` and `project_deliverables`.
4. Move the task surface: the project detail "Tasks" section and `/tickets` read/write tickets on the
   **gateway**; the registry's `/v1/projects/{slug}/tasks` + `/deliverables` endpoints are retired.
   (web is already a multi-service proxy, so the project page fanning out to the gateway for its task
   list is consistent with how it already works.)

## Consequences

**Positive:**
- One Tasks domain — the item you see in a project is the same item as on the Tasks list; no more
  "add a task, nothing in tickets."
- Tasks are first-class and project-optional → quick capture, group later.
- External binding (GitHub Issues / JIRA) attaches to the real Tasks item, at the project level.
- Deliverables land where the commitment actually is (paid/consultancy), not on free projects.

**Negative / trade-offs:**
- Schema + data migration; retires two tables; task storage moves registry → gateway.
- Status reconciliation touches existing rows and the external-status maps.
- A temporary gap: no Deliverables UI until the Consultancy/Store ADR lands.

## Scope shipped

This ADR landed **Ring 0 + Ring 1**:

- **Ring 0** — the merge itself: the unified `tickets` table + migration, the draft→promote lifecycle
  and `/promote` endpoint, project-optional tasks, assignees, the reconciled status vocab, the
  unified **Tasks list** (the old `/tickets` page), and **project detail** reading/writing the
  gateway tickets.
- **Ring 1** — surfacing tasks where partners already work: a **"My tasks"** card on the dashboard
  (assignee = the viewing partner) and a **"Tasks this agent owns"** section on agent detail
  (assignee = that agent).

## What's deferred

**Ring 2** is deferred to a future **ADR-0073** (proposed): MCP **task verbs** (so agents can
create/update tasks through the tool surface), **spawn-a-task-from-a-review/forum** (promote a
discussion into a tracked task), and **assignment notifications** (notify the partner/agent when a
task is assigned to them).

Also deferred (as before): formal Deliverables (Consultancy + Store domains); the Store domain
itself; GitHub-style multiple **views** (board / roadmap) over tasks; and the fine detail of
project-level vs per-ticket binding precedence (ADR-0070 owns the binding mechanics; this ADR only
names the project as the anchor).

## Alternatives considered

- **Keep two domains, disambiguate in the UI only.** Rejected — leaves the redundant
  `project_tasks`/`tickets` split and the "add a task → nothing in Tickets" trap in place.
- **Require a project for every task.** Rejected — standalone quick-capture tasks that can be grouped
  later (the GitHub draft-issue pattern) is explicitly wanted.

## References

- ADR-0045 — collaboration projects (partially superseded: `project_tasks`, `project_deliverables`)
- ADR-0066 — spine-and-adapter; the Tasks/Track domain and Tickets spine
- ADR-0070 — partner-level integration credentials + binding ownership
- ADR-0044 — consultancy engagement level (future home of Deliverables)
- ADR-0073 *(future / proposed)* — Ring 2: MCP task verbs, spawn-from-review/forum, assignment notifications
- FR23 / FR48 / FR49 / FR50
