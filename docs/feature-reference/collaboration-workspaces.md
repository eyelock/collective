# Tutorial 31: Collaboration workspaces (PRD FR23, FR48, FR49, FR50)

Every engagement you've met so far is **bilateral** — a question, a review, a consultancy: one asker, one target. This tutorial introduces the platform's first **N-party** primitive: a **collaboration project** where several Partners *and* their agents work in one shared space, tracking work together. It's the moment the PRD's renovation story comes true — *"Sam's project management agent, Marcus's property agent, Alex's costing input, and Jo's compliance agent all present directly."*

This chapter is about the **project** angle — convening the space, membership, and grouping work. The unit of work itself is the unified **Task** (one item across the whole platform); its full lifecycle — quick-capture draft → promote → bind, standalone vs in-project, assignment, and the status vocab — lives in its own chapter, [Tasks](./tasks.md) ([ADR-0072](../architecture/adr/0072-unify-tasks-and-tickets.md)). Here we only show how a project groups Tasks.

The automated twin is [`tests/e2e/31-collaboration-workspaces.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/31-collaboration-workspaces.sh).

## Why it's a new domain, not a bigger review

A review thread is bilateral *in its schema* (`asker_partner` ↔ `target_partner`, one `agent_id`). A project is symmetric and N-way: there is no asker or target, membership is shared, and the centre of gravity is **structured work** (Tasks), not a conversation. So projects are their own registry domain — `projects`, `project_agents` — sitting **beside** workspaces, not inside one ([ADR-0045](../architecture/adr/0045-collaboration-projects-domain.md)). The Tasks themselves live in the gateway-owned `tickets` spine and are *referenced* by a project through their (now optional) `project_id` ([ADR-0072](../architecture/adr/0072-unify-tasks-and-tickets.md)) — the project no longer owns a separate `project_tasks` table.

| FR | What it means | Where it lives |
|---|---|---|
| FR48 | Partners participate in projects | registry `POST /v1/projects`, `/members` |
| FR49 | agents present **directly**, no relay | registry `/agents` + `assignee_agent` on a Task |
| FR50 | shared structured tasks/statuses | gateway Tasks (`/v1/tickets`), filtered by `project_id` |
| FR23 | the Concierge **suggests** a project | gateway `GET /v1/projects/suggestions` |

## The model

A project is **collective-scoped** — a peer of workspaces — because its members are drawn from *many* workspaces. Membership is split deliberately:

- **Partner membership is RBAC.** A Partner is "in" a project exactly when they hold a project-scoped role (`project.owner` / `project.member`) — a `role_assignment` at `scope_type='project'`. There is no `project_members` table, for the same reason there's no `workspace_members` table. This adds `'project'` as a third RBAC scope ([ADR-0015](../architecture/adr/0015-rbac-schema-permission-slugs-not-roles.md)).
- **Agent membership is a thin table.** Agents aren't RBAC subjects (they live beside RBAC like `agent_acls`), so they get a `project_agents` row. Crucially, **an agent acts on behalf of its owner** (FR49): every write it makes is attributed `(agent_id, owner_partner)` and stays accountable to that Partner — never an ownerless principal. "No relay" means any member can reach the agent in the project without its owner conducting; it does *not* mean the agent floats free.

**Creation** is the one action not gated by a permission slug — a project-scoped role can't gate creating a project that doesn't exist yet. So creation is gated only by authenticated collective membership, and the creator is granted `project.owner` atomically (the bootstrap exception, documented in ADR-0045).

## Setup

```bash
REGISTRY_URL=http://localhost:7101
GATEWAY_URL=http://localhost:7100
for u in sam kai noor; do
  name="$(echo "$u" | tr '[:lower:]' '[:upper:]')_TOKEN"
  eval "$name=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
    -H 'Content-Type: application/x-www-form-urlencoded' \
    -d "grant_type=password&client_id=collective-platform&username=$u&password=dev" \
    | python3 -c 'import json,sys; print(json.load(sys.stdin)["access_token"])')"
done
# Kai's own copy of tell-me-a-joke. The collective owns the seeded template, which cannot join a project.
JOKE_ID=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/workspaces/kai/agents?collective_id=c0" \
  | python3 -c "import json,sys; print(next(a['agent_id'] for a in json.load(sys.stdin)['agents'] if a['name']=='tell-me-a-joke'))")
```

## T31.1–T31.3: Sam assembles the project (FR48, FR49)

Sam creates the project (becoming `project.owner`), adds Noor as a member, and admits Kai's agent — three workspaces converging in one space.

```bash
PROJECT=$(curl -s -X POST "$REGISTRY_URL/v1/projects" -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"slug":"riverside","display_name":"Riverside Renovation"}')
RIVERSIDE_ID=$(echo "$PROJECT" | python3 -c 'import json,sys; print(json.load(sys.stdin)["project_id"])')
curl -s -X POST "$REGISTRY_URL/v1/projects/riverside/members" -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" -d '{"username":"noor","role_slug":"project.member"}'
curl -s -X POST "$REGISTRY_URL/v1/projects/riverside/agents" -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" -d '{"agent_id":"'"$JOKE_ID"'"}'
```

## T31.4–T31.6: Group the work (FR50)

A Task is the platform's single unit of work, and it is **project-optional** — you give it a `project_id` to file it under this project (and can move it in or out later). A Task is assignable to a Partner **or an agent** — the FR49 payoff is that an agent member can *own* a unit of work. Statuses move through `todo → in_progress → blocked → done`.

Tasks live on the **gateway** now (the `/v1/tickets` Tasks spine), not on a registry `/projects/.../tasks` endpoint. To file one under this project, pass the project's id as `project_id`:

```bash
TASK=$(curl -s -X POST "$GATEWAY_URL/v1/tickets" -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"project_id":"'"$RIVERSIDE_ID"'","title":"Draft the renovation timeline","body":"timeline for phases 1-3","assignee_agent":"'"$JOKE_ID"'"}')
TASK_ID=$(echo "$TASK" | python3 -c 'import json,sys; print(json.load(sys.stdin)["ticket_id"])')

curl -s -X PATCH "$GATEWAY_URL/v1/tickets/$TASK_ID" -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" -d '{"status":"in_progress"}'
```

> The Task is born a **draft** (it shows a draft badge); promoting it, binding it to GitHub/JIRA, and moving it between projects are all covered in the dedicated [Tasks](./tasks.md) chapter — this one stays on the *project* angle.
>
> **Deliverables are retired.** The old `project_deliverables` table is gone ([ADR-0072 §5](../architecture/adr/0072-unify-tasks-and-tickets.md)): a formal, *accepted* deliverable belongs to the paid **consultancy** tier ([Consultancy Engagement Level](./consultancy-level.md)), not to free projects. A project now groups Tasks only.

## T31.7–T31.9: The composed overview, and a member's read

`GET /v1/projects/{slug}` composes the whole project in one fetch — members, agents, and the Tasks filed under it (the web app fans out to the gateway for that list, since Tasks now live there). Noor, a member, can read it because their `project.member` role grants `project:read`.

```bash
curl -s "$REGISTRY_URL/v1/projects/riverside" -H "Authorization: Bearer $NOOR_TOKEN" | python3 -m json.tool
```

## T31.10: FR23 — the Concierge suggests a project

The Concierge doesn't need a new signal store for this. The evidence that work has *outgrown* bilateral Q&A is already in `interactions` (caller × the distinct owner-Partners they've engaged). The gateway derives it on read — when a Partner has been working with **two or more** other Partners' agents, it suggests convening a project. (Contrast `demand_signals`, which records the *opposite*: demand that matched *nobody*.)

```bash
curl -s "$GATEWAY_URL/v1/projects/suggestions" -H "Authorization: Bearer $SAM_TOKEN" | python3 -m json.tool
```

Sam has not yet worked with two other Partners' agents on a fresh stack, so the response there is
`"suggested": false`. After that work, it has this shape:

```jsonc
{
  "suggested": true,
  "suggestion": {
    "partners": [{"username": "marcus", "interactions": 5}, {"username": "jo", "interactions": 2}],
    "agents":   [{"name": "property", "owner_username": "marcus"}],
    "total_interactions": 7,
    "rationale": "You've engaged 2 other Partners' agents recently — a shared project would let them collaborate directly..."
  }
}
```

## T31.11–T31.13: The boundaries

- **Unauthenticated** reads are rejected `401` — no `?collective_id=` back door ([ADR-0031](../architecture/adr/0031-service-trust-boundary-and-auth-model.md)).
- A **non-member** (Kai is the agent's owner but not a Partner member here) is denied `project:read` with `403` — project authority is per-project RBAC, not collective-wide.
- A task with **no title** is rejected `400`.

## From the CLI

If you ran the steps above, the project `riverside` exists, so skip `project create`.

```bash
collective login -user sam -password dev
collective project create -slug riverside -name "Riverside Renovation"
collective project member add riverside noor -role project.member
collective project agent add riverside "$JOKE_ID"
collective project show riverside
collective project suggest          # the Concierge's FR23 hint

# File a Task under the project. Full Task lifecycle: the Tasks chapter.
collective project task add -title "Draft the timeline" -description "phases 1-3" \
  -assignee-agent "$JOKE_ID" riverside   # flags before the project slug
collective project task status riverside <task_id> in_progress
```

## In the web UI

Project page with members and agents present.

![Project page with members and agents present](images/collaboration-workspaces-project.png)

Project page with members, agents, per-member agent shares and tasks.

![Project page with members, agents, per-member agent shares and tasks](images/collaboration-workspaces-projshare.png)

Project collaboration view with conversation and tasks.

![Project collaboration view with conversation and tasks](images/collaboration-workspaces-collabproj.png)

Under the new **Collaboration** group: **Projects** (`/projects`) lists the projects you belong to, shows the Concierge's suggestion banner when one fires, and offers a create form. A project's page renders members, the agents present, and the Tasks filed under it (with inline status changes and the draft badge). The standalone **Tasks** list (and quick-capture, promote, and binding) is the [Tasks](./tasks.md) chapter.

## What you learned

- A project is the platform's first **N-party** primitive — symmetric membership and structured work, not a bigger review.
- **Partner membership rides RBAC** (`scope_type='project'`); **agent membership** is a thin table, and an agent always acts **on behalf of its owner** (FR49) — present directly, but never unaccountable.
- **FR23 is a read** over `interactions`, not a new signal store — the opposite of `demand_signals`.
- Project **creation** is the deliberate RBAC bootstrap exception (ADR-0045); everything else is permission-slug gated.

## What's NOT here yet

- **Autonomous agent action.** An agent can be assigned work and acts on its owner's behalf, but event-triggered "the agent updates the timeline on its own" is a later increment — the foundations (membership, attribution) are in place for it. (Agents creating/updating Tasks through MCP task verbs is Ring 2, deferred — ADR-0073.)
- **Suggestion dismissal.** The FR23 suggestion is computed fresh each read; "don't suggest this again" state is deferred.
- **Formal deliverables.** The old `project_deliverables` table is retired ([ADR-0072 §5](../architecture/adr/0072-unify-tasks-and-tickets.md)); an *accepted* deliverable is a property of the paid [consultancy](./consultancy-level.md) tier (and ultimately the Store domain), not of a free project.
