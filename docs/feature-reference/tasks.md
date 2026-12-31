# Tutorial 44: Tasks, First-Class (ADR-0072)

Across the platform, a **Task** is the single unit of work. There is no longer a separate "project
task" and "ticket": [ADR-0072](https://github.com/eyelock/collective/blob/main/docs/architecture/adr/0072-unify-tasks-and-tickets.md)
collapsed them into one gateway-owned item (the `tickets` spine, the Tasks-domain peer of Forums for
Discussion). This chapter teaches that item end to end — quick-capture as a **draft**, **promote** to
a committed task, optionally **bind** it to GitHub Issues or JIRA, file it under a project (or leave
it standalone), assign it to a partner or an agent, and move it through its status lifecycle.

The automated twin is [`tests/e2e/44-tasks-first-class.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/44-tasks-first-class.sh).

## Two independent axes

A Task is described by **two axes that do not collapse into one**:

| Axis | Values | Changed by |
|------|--------|------------|
| **committed?** (`lifecycle`) | `draft` → `ticket` | `POST /v1/tickets/{id}/promote` |
| **bound?** (external sync) | unbound → bound (GitHub / JIRA) | `POST /v1/tickets/{id}/bindings` |

- A Task is **born a draft** — uncommitted quick-capture. It stands on its own, is native-only (no
  external sync), and the UI shows a **draft badge**.
- **Promote** commits it to a **ticket**. Promotion is idempotent — promoting an already-committed
  ticket is a no-op.
- **Binding** is a separate concern (the mechanics live in [ADR-0070](https://github.com/eyelock/collective/blob/main/docs/architecture/adr/0070-partner-integration-credentials.md)
  and the [External Integrations](./integrations.md) chapter). Binding **requires**
  `lifecycle='ticket'`, so binding a draft **auto-promotes** it first.

So a Task is one of: `draft` (uncommitted) · `ticket` (committed, unbound) · `ticket` + bound. There
is no "bound draft."

## Project-optional

A Task has a **nullable `project_id`**. Create one with no project and it stands alone on the Tasks
list; pass a `project_id` and it's filed under that project. You can **move it in or out** later by
PATCHing `project_id` (a non-null pointer to `""` clears it). A [project](./collaboration-workspaces.md)
is an *optional grouping*, not a required container.

## Assignment

A Task can be assigned to a **partner XOR an agent** (`assignee_partner` / `assignee_agent`, never
both — the DB enforces it). Assigning to an agent is the FR49 payoff: an agent can *own* a unit of
work. Assignment is what powers the two Ring 1 surfaces below.

## Status lifecycle

The reconciled vocabulary is **`todo | in_progress | blocked | done`** (the richer set absorbed from
the old project tasks; it supersedes the old `open|in_progress|closed`). Inbound external sync maps
`open↔todo` and `closed↔done`; the adapter-raw value still lives in `external_status`.

## Where Tasks appear

| Surface | What it shows | Ring |
|---------|---------------|------|
| **Tasks list** (`/tickets`) | every Task, with an *optional* project filter (incl. "no project") | 0 |
| **Project detail** | the Tasks filed under that project, with inline status changes | 0 |
| **Dashboard — "My tasks"** | Tasks assigned to the viewing partner | 1 |
| **Agent detail — "Tasks this agent owns"** | Tasks assigned to that agent | 1 |

## Setup

```bash
source tests/e2e/lib.sh   # from the repository root; defines acquire_token
KAI_TOKEN=$(acquire_token kai)
```

## Walkthrough

### Quick-capture: a Task is born a draft

```bash
POST /v1/tickets   { "title": "Sketch the landing page", "body": "hero + 3 sections" }
```

**Expected (T44.1–T44.2):** a `ticket_id` is returned; fetching it (`GET /v1/tickets/{id}`) shows
`lifecycle = "draft"` and `status = "todo"`. No `project_id` was supplied, so it is **standalone**.

### Promote: commit the draft to a ticket

```bash
POST /v1/tickets/{id}/promote
```

**Expected (T44.3–T44.4):** `status: ok`; the Task is now `lifecycle = "ticket"`. Promoting it again
is a no-op (still `ok`, still `ticket`).

### Project-optional: move a Task in and out

```bash
PATCH /v1/tickets/{id}   { "project_id": "<project-uuid>" }   # file under a project
PATCH /v1/tickets/{id}   { "project_id": "" }                 # move it back out
```

**Expected (T44.5–T44.6):** after the first PATCH the Task carries that `project_id` and appears in
the project's Tasks; after the second it is standalone again.

### Assignment: a partner XOR an agent

```bash
PATCH /v1/tickets/{id}   { "assignee_agent": "<agent-uuid>" }
POST  /v1/tickets        { "title": "x", "body": "y",
                           "assignee_partner": "<p>", "assignee_agent": "<a>" }   # both → rejected
```

**Expected (T44.7–T44.8):** the assign succeeds and the Task shows that assignee; setting **both**
assignees in one request is rejected `400` (at most one).

### Status moves through the reconciled vocab

```bash
PATCH /v1/tickets/{id}   { "status": "in_progress" }
PATCH /v1/tickets/{id}   { "status": "nonsense" }     # rejected
```

**Expected (T44.9–T44.10):** `in_progress` (and `blocked`, `done`) are accepted; a value outside
`todo|in_progress|blocked|done` is rejected `400`.

### Who can touch a Task — the anchor decides

Every Task is anchored: it lives in a **project**, was spawned from a **source collaboration**
(a review, consultancy, or discussion), or **stands alone**. The anchor decides who can see and
change it:

| Anchor | Who sees it | Who changes it |
|---|---|---|
| project | project members (+ the author and assignee) | project members |
| source collaboration | the collaboration's parties (+ author/assignee) | the parties |
| standalone | the author and the assignee | the author and the assignee |

An agent assignee counts through its **owner** — assigning a Task to someone's agent admits that
person. A Task you cannot see answers `404` everywhere, exactly as if it didn't exist; a Task you
can see but not change answers `403` with a plain-language reason. Binding and unbinding a Task to
an external tracker counts as changing it.

```bash
# Noor holds no role on Kai's project:
GET   /v1/tickets/{kai_project_task}       # → 404 — silently invisible
GET   /v1/tickets                          # → her list excludes it

# Sam opened a review with Kai, then spawned a Task from it:
POST  /v1/tickets  { "source_kind": "review", "source_id": "<thread>" }   # Sam: 200 (party)
                                                                          # Noor: 403 (stranger)
```

**Expected (T44.19–T44.27):** the non-member's GET/PATCH return `404` and her list never contains
the project or review Tasks; both review parties can work the source-anchored Task; a stranger
cannot spawn a Task from a review she isn't part of.

### Binding auto-promotes a draft

Create a fresh draft, then bind it to an external container without promoting first:

```bash
POST /v1/tickets        { "title": "Ship it", "body": "..." }     # draft
POST /v1/tickets/{id}/bindings   { "adapter": "github_issues", "container_ref": "owner/repo",
                                   "partner_integration_id": "<id>" }
```

**Expected (T44.11–T44.12):** the binding is created **and** the Task is now `lifecycle = "ticket"` —
binding auto-promoted it. (The full binding/sync mechanics are the [External Integrations](./integrations.md)
chapter; here we only assert the auto-promote.)

## From the CLI

The CLI creates a task inside a project and changes a task's status. It has no command for a
standalone task, for promote or for a task list: use the requests in the walkthrough, or the web UI.

Log in as Kai and make sure that the project exists. If `riverside` is already there, the second
command reports an error and you can continue.

```bash
collective login -user kai
collective project create -slug riverside -name "Riverside Renovation"
collective workspace agent list            # note the agent_id of your tell-me-a-joke
```

Add a task. Put the flags before the project slug, and give both `-title` and `-description`. To
assign the task, add `-assignee-agent <agent_id>` or `-assignee-partner <partner_id>` before the slug.

```bash
collective project task add -title "Draft the timeline" -description "Phases and dates" riverside
```

Expected (your `ticket_id` differs):
```
{
  "status": "ok",
  "ticket_id": "<UUID>"
}
```

Change its status, with the `ticket_id` from that output:

```bash
collective project task status riverside <task_id> in_progress
```

Expected:
```
{
  "status": "ok"
}
```

## In the web UI

New task form with title, details, assignee and project fields.

![New task form with title, details, assignee and project fields](images/tasks-start-task.png)

Task view with status control and reply box.

![Task view with status control and reply box](images/tasks-collabtask.png)

Agent Engage tab with Ask a question, Start a review and Consider consultancy buttons.

![Agent Engage tab with Ask a question, Start a review and Consider consultancy buttons](images/tasks-agent-engage.png)

The standalone **Tasks** list (`/tickets`) shows every Task with a **draft badge** on the
uncommitted ones, a **Promote** action, and an optional project filter. A **project's** page renders
the Tasks filed under it with inline status changes. The **dashboard** carries a **"My tasks"** card
(your assignments) and an **agent's** detail page carries a **"Tasks this agent owns"** section.

## What this proves

- One Tasks item — what you see in a project is the same item as on the Tasks list (no more "add a
  task, nothing in Tickets").
- **Two independent axes**: *promote* commits (lifecycle), *bind* syncs externally — and binding a
  draft auto-promotes it. There is no bound draft.
- Tasks are **project-optional** and **assignable** (partner XOR agent), surfacing on the dashboard
  and agent detail for whoever owns the work.
- **The anchor decides who's in**: project Tasks for project members, source Tasks for the
  collaboration's parties, standalone Tasks for their author + assignee — and everyone else gets a
  silent `404`, never a confirmation the Task exists.

## What's NOT here yet

Ring 2 is deferred to a future **ADR-0073**: **MCP task verbs** (agents creating/updating Tasks
through the tool surface) and **assignment notifications** (notify the partner/agent when a Task is
assigned to them).
Formal, *accepted* **Deliverables** remain a property of the paid [consultancy](./consultancy-level.md)
tier (and ultimately the Store domain), not of free Tasks or projects.
