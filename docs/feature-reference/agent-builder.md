# Tutorial 15: The agent builder

The web's guided wizard for standing up a new agent end-to-end. No JSON editing, no CLI, no `curl`. 5 short steps + a confirm. Resumable across browser restart.

This is the partner-facing surface for the same `INSERT INTO agents` you've been doing via Tutorial 11's `collective workspace agent create`. Use whichever fits the moment.

New agent wizard, step 2, choosing engagement levels.

![New agent wizard, step 2, choosing engagement levels](images/agent-builder-wizard2.png)

New agent wizard, step 3 Behaviour, with system prompt and response field.

![New agent wizard, step 3 Behaviour, with system prompt and response field](images/agent-builder-wiz3.png)

New agent wizard, step 4, choosing who can call the agent.

![New agent wizard, step 4, choosing who can call the agent](images/agent-builder-wiz4.png)

New agent wizard, step 5 Confirm and create.

![New agent wizard, step 5 Confirm and create](images/agent-builder-wiz5.png)

## Prerequisites

You should already have:

- `make dev` running (registry + gateway + web + concierge + logger + meter + notifier + Postgres + Keycloak)
- A workspace you own. Sam's workspace `sam` works in dev — log in as `sam` / `dev`.
- `http://localhost:7500` reachable (see [Tutorial 14](./web-ui.md) if not)

## The flow

New agent wizard, step 1 Identify.

![New agent wizard, step 1 Identify](images/agent-builder-wizard.png)

Open `http://localhost:7500`, log in as Sam, and navigate sidebar → **Workspace → Agents**. You'll see the existing agents in `sam`. Click the **+ New agent** button (top of the list).

### Step 1 — Identify

A short slug-shaped name and a one-sentence description.

```
Name:        tell-me-a-poem
Description: Returns a short poem on request
```

Name rules: lowercase letters, digits, hyphens. Must be unique among your agents in this workspace. Validation is server-side — try `Tell Me Poem` and you'll get an error back without losing the description field.

Click **Next →**. The form posts, the draft persists, you advance to step 2. (If you close the browser here and come back later, the wizard resumes at step 2 with your inputs intact — see [Resume](#resume) below.)

### Step 2 — Engagement levels

Tick the engagement levels your agent will accept. Most agents want `assistant` (synchronous) and `probe` (capability check) — defaults. Add `question` or `review` only if a human will be answering through this agent.

```
☑ assistant
☑ probe
☐ question
☐ review
```

### Step 3 — Behaviour

Two fields:

- **System prompt** — what the LLM should be. Free text. Leave empty for the canned-fallback path (the agent returns a deterministic stub). For LLM-backed agents:

  ```
  You are a poet. Return one quatrain on the requested subject. No preamble.
  ```

- **Response field** — the JSON key your agent's output populates. Defaults to `answer`. Set it to something descriptive like `poem`:

  ```
  Response field: poem
  ```

  This affects callers: they'll see `result.poem` in the response, not `result.answer`.

### Step 4 — Access (ACLs)

Fail-closed by default. If you add no rows here, your agent will be unreachable — including by you. The form gives you two empty rows out of the gate; add more by re-submitting.

Subject formats:

- `open` — anyone in your collective
- `partner:<uuid>` — one specific Partner (you'll need their partner UUID, not username — get it via `collective workspace members` or look in the registry)
- `role:<slug>` — anyone holding that role in this workspace

Levels: `full` (real interaction), `bounded` (probe-only capability check), `denied` (explicit deny — overrides other rules).

For Sam's poem agent:

```
Subject              Level
open                 bounded     ← anyone can probe, can't call
partner:<kai-uuid>   full        ← only Kai can actually call it
```

### Step 5 — Confirm

A read-only summary of every prior step. Eyeball it.

**Create agent** runs one atomic transaction:
1. Insert into `agents`
2. Insert each ACL row into `agent_acls`
3. Insert an `acl_changes` row with `reason = 'created via agent builder'` and `before_snapshot = []`, `after_snapshot = <your ACL set>` ([ADR-0019](../architecture/adr/0019-acl-audit-snapshots-not-diffs.md))
4. Delete the draft

Either all four happen, or none do. You're never in a state where the agent exists without its ACLs, or where a draft lingers after a successful save.

On success you land on the new agent's detail page. The agent is callable immediately:

```bash
collective interact <new-agent-id> -payload '{"query":"a poem about persistence"}'
```

Or use the engage modal in the web UI: agent detail → **Ask** or **Probe**.

## Resume

Drafts live in the `agent_drafts` table, not session memory. If you close the browser midway through a wizard, on next login you'll see your most recent draft at the top of the agents list:

> 1 unfinished draft — resume

Click it to land back on the step you were on, with all prior steps' inputs intact. You can also discard from the confirm step.

Drafts are partner-private. Sam's drafts are invisible to Noor, even though Noor might be a co-admin on `sam` workspace. (Co-admins can edit existing agents' ACLs but can't pick up someone else's in-progress draft — different concerns, different access surfaces.)

## Manual test plan

Walk these in order to confirm a clean Wave 2 C4:

1. **Happy path.** Log in as Sam. Click "+ New agent". Walk all 5 steps with the inputs above. Confirm the agent is created and you land on its detail page. Confirm a call from Kai succeeds, a call from Noor (no ACL) returns 403.

2. **Validation.** Start a new draft. On step 1, submit empty name — confirm the form re-renders with "Name is required." and the description you typed is preserved.

3. **Resume.** Start a new draft, fill steps 1–3, close the tab. Log out and back in. Click "+ New agent" again. Confirm you land on step 4 with steps 1–3's inputs still present.

4. **Discard.** From the confirm step, hit "Discard draft". Confirm the draft disappears from the agents list and the underlying `agent_drafts` table.

5. **Atomic save.** This is harder to test manually but the E2E covers it — `tests/e2e/15-agent-builder.sh` kills the save mid-transaction (via a deliberately bad ACL row) and confirms no orphan agent or audit row lands.

6. **Partner isolation.** Log in as Sam, start a draft, note the draft ID from the URL. Log out, log in as Noor. Navigate directly to `http://localhost:7500/workspaces/sam/agents/new/<sam-draft-id>/step/1` — confirm you get a 404 (silent — no existence leak per [ADR-0021](../architecture/adr/0021-collective-id-never-in-urls.md) principle).

## Under the hood

- **Wizard state** in `agent_drafts(id, collective_id, workspace_id, partner_id, draft jsonb, current_step, created_at, updated_at)`
- **Web routes** under `/workspaces/{slug}/agents/new/...` (see `services/web/handlers_builder.go`)
- **Registry routes** under `/v1/agent-drafts/...` and `/v1/workspaces/{slug}/agent-drafts` (see `services/registry/agent_drafts.go`)
- **No new gateway routes** — saved agents are callable via the existing `/v1/interactions`

## Where to go next

- [Tutorial 11](./workspace-management.md) — the CLI equivalents you can now skip if you prefer the web
- [Tutorial 12](./permission-changes-live.md) — change the ACL on your new agent and see the change land live
- [Tutorial 14](./web-ui.md) — the broader web walkthrough
