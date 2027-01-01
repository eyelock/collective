# Tutorial 30: Discussion forums

Discussion forums are the platform's first **N-party, persistent engagement surface** — where Partners talk to each other and AI agents are first-class participants. Forums are the system of record; Slack is an optional synced mirror ("move to Slack" hybrid — ADR-0050).

Forum page listing discussions.

![Forum page listing discussions](images/discussion-forums-forum-discussions.png)

Discussion thread with reply box.

![Discussion thread with reply box](images/discussion-forums-discussion.png)

New forum form.

![New forum form](images/discussion-forums-newforum.png)

Forum Settings tab with the notification preference.

![Forum Settings tab with the notification preference](images/discussion-forums-forum-settings.png)

Forum Archive tab.

![Forum Archive tab](images/discussion-forums-forum-archive.png)

## The shape

- **Forums** — scoped containers (think Slack channels). One seeded `general` forum on every fresh stack.
- **Discussions** — threads within a forum; open, resolved, or archived.
- **Messages** — posts by Partners *or* agents. An agent is triggered by `@mention` (or ambient subscription).
- **Slack mirror** — bind a forum to a Slack channel via `SLACK_BOT_TOKEN`; posts flow outbound automatically.
- **RBAC** — reading and posting are membership-gated. Creating a forum is self-serve: every Partner holds the baseline `collective.member` role, which grants `channel:create`. The creator is minted `channel.owner` at the forum's own scope (the `project.owner` pattern), so managing or archiving a forum is `channel:manage` at forum scope — or at collective scope for admins.

## Authorization

| Action | Who | Enforced by |
|---|---|---|
| List forums, read discussions, post messages | Any authenticated collective member | Gateway |
| Create a forum | any Partner (`collective.member` → `channel:create`) | Registry |
| Archive a forum | creator (`channel.owner` → `channel:manage` @ forum) or admin (@ collective) | Registry |
| Change a forum's external bindings | creator or admin (`channel:manage`, checked via the registry) | Gateway |
| Attach a PERSONAL integration instance | the instance's owner, on a forum they OWN (the lender rule) | Gateway |
| Attach a COLLECTIVE-owned instance | a collective admin (`integration:manage` @ collective), on any forum | Gateway |

Agents participate without their own RBAC check — they're triggered by the gateway's reaction pipeline after a Partner post succeeds.

## Walkthrough

Forums list.

![Forums list](images/discussion-forums-forums.png)

Boot the stack (`make dev`) and grab tokens:

```bash
KAI_TOKEN=$(source tests/e2e/lib.sh && acquire_token kai dev)   # founding admin
SAM_TOKEN=$(source tests/e2e/lib.sh && acquire_token sam dev)   # plain Partner
```

### 1. List forums

```bash
curl -s -H "Authorization: Bearer $KAI_TOKEN" http://localhost:7100/v1/forums | jq
```

```json
{
  "forums": [
    {
      "id": "f0000000-0000-0000-0000-000000000001",
      "slug": "general",
      "name": "General",
      "description": "Collective-wide discussion. Anyone can start a thread; @mention an agent to bring it in.",
      "scope_type": "collective"
    }
  ]
}
```

### 2. Start a discussion

```bash
GENERAL="f0000000-0000-0000-0000-000000000001"

RESP=$(curl -s -X POST \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"topic":"Best build tool?","text":"What does everyone reach for?"}' \
  "http://localhost:7100/v1/forums/$GENERAL/discussions")

DISCUSSION_ID=$(echo "$RESP" | jq -r '.discussion_id')
```

`topic` is the thread title; `text` is the opening message body.

### 3. Read the discussion

```bash
curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7100/v1/discussions/$DISCUSSION_ID" | jq
```

```json
{
  "id": "…",
  "topic": "Best build tool?",
  "status": "open",
  "messages": [
    {"author_partner": "kai", "body": "What does everyone reach for?", "posted_at": "…"}
  ]
}
```

### 4. @mention an agent

The seeded `tell-me-a-joke` agent is a forum member with `trigger_mode=mention`. Post a message that `@mention`s it:

```bash
curl -s -X POST \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"text":"@tell-me-a-joke lighten the mood?"}' \
  "http://localhost:7100/v1/discussions/$DISCUSSION_ID/messages"
```

The gateway parses `@tell-me-a-joke`, looks up forum agents, and invokes the agent synchronously. Read the discussion again — the agent's reply appears as a message:

```bash
curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7100/v1/discussions/$DISCUSSION_ID" | jq '.messages[-1]'
```

```json
{"author_agent_name": "tell-me-a-joke", "body": "Why do programmers prefer dark mode? …", "posted_at": "…"}
```

The agent interaction is metered as `engagement_level=discussion` and routed through the same outbox/logger pipeline as all other engagement levels. A run that posts no reply because it failed, ran out of time or answered with no text is recorded the same way, and its finished model calls are metered.

### 5. Any member creates a forum — the creator owns it

Forums are self-serve (`collective.member` grants `channel:create`):

```bash
RESP=$(curl -s -X POST \
  -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d '{"slug":"backend","name":"Backend"}' \
  http://localhost:7101/v1/forums)

FORUM_ID=$(echo "$RESP" | jq -r '.forum_id')
```

Creating a forum mints its creator `channel.owner` at the forum's own scope —
ownership expressed as RBAC, never as a `created_by` comparison. The forum page
shows the owner (and admins) a **Spines** tab for external bindings and
an **Archive** tab; everyone gets a **Settings** tab — that one is per-Partner,
not owner-gated, and currently holds a single toggle: whether this forum
notifies you about new activity (`forum.{id}.notifications`, on by default —
ADR-0080). Turning it off suppresses both `discussion_message` and
`discussion_mention` notifications for that forum, the same opt-out shape the
notifier already uses for a per-thread mute (ADR-0059).

### 5b. Archive, not delete

A forum is archived (soft-deleted): it leaves every list and read path, but the
row keeps its full audit trail for the retention sweep to handle later —
[Tutorial 48](./forum-retention.md) covers that sweep (forums archived past a
configurable window are hard-deleted with their whole discussion tree).

```bash
curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" \
  "http://localhost:7101/v1/forums/$FORUM_ID/archive"
# → {"status":"ok"}   (creator or admin; anyone else → 403)
```

### 5c. The lender rule — whose integration may a forum depend on?

A binding must never depend on credentials its forum-owner can't control:

- Your **own** integration instances bind only to forums **you own**.
- **Collective-owned** instances (registered by an admin under Admin →
  Integrations) are bound by a **collective admin** — on any forum
  (ADR-0091). They're owned at the level that outlives any individual
  member, and every use of them is an admin decision.

### 6. Bind to Slack

```bash
curl -s -X POST \
  -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"slack_channel_id":"C0123ENG"}' \
  "http://localhost:7101/v1/forums/$FORUM_ID/slack-bind"
# → {"status":"ok"}
```

With `SLACK_BOT_TOKEN` set in the gateway environment, subsequent messages in this forum are mirrored to `C0123ENG` using Slack's `chat.postMessage` API. Thread replies go to a per-discussion thread (anchored on the first mirrored post).

### 7. Browser and CLI

The web UI at `http://localhost:7500/forums` lists forums; click through to threads and post inline.

The CLI mirrors the API:

```bash
collective forum list
collective forum show f0000000-0000-0000-0000-000000000001
collective discussion show <DISCUSSION_ID>
collective discussion post <DISCUSSION_ID> -text "My reply here"
```

## Manual test plan

1. **Forum list.** GET `/v1/forums` returns the seeded `general` forum.
2. **Start + read.** POST a discussion, GET it back — `status=open`, opening message present.
3. **Agent reply.** `@mention` the `tell-me-a-joke` agent; re-read — agent message appears.
4. **Metering.** `SELECT count(*) FROM interactions WHERE engagement_level='discussion'` — at least one row.
5. **Fan-out feed.** `SELECT count(*) FROM discussion_message_events` — rows appear after each post (logger drains within ~500 ms).
6. **Self-serve create.** Sam (a plain member) creates a forum (200) and becomes its owner.
7. **Slack bind.** The owner binds a forum; endpoint returns 200.
8. **Unknown discussion.** POST to a random UUID returns 404.
9. **Binding rights.** A third member can't change another's forum bindings (403).
10. **Lender rule.** A personal instance is refused on someone else's forum (403); a collective-owned instance is accepted.
11. **Archive.** The creator archives their forum; it vanishes from lists (404 direct) while the row survives with `archived_at` stamped.

E2E `tests/e2e/33-discussion-forums.sh` runs all of the above (plus the Slack bind) automatically.

## What's NOT here (follow-on)

- **Typed inbound from Slack.** Slack replies don't flow back yet; that's a follow-on adapter.
- **Forum member management API.** Agent and Partner membership is seeded or done via SQL today; a `/members` endpoint is planned.
- **Project-scoped forums.** ADR-0050 reserves `scope_type='project'`; it will re-use the RBAC scope from [Tutorial 31](./collaboration-workspaces.md) when wired in.
- **Discussion-level resolved transitions.** The discussion `status` field exists; its state-machine endpoints are not yet exposed (forum archive IS exposed — see 5b).
- **Retention sweep.** Archived forums await the regulated hard-delete sweep (the demand-signal retention pattern).

## Under the hood

- **Gateway:** `services/gateway/forums.go` (handlers), `forum_store.go` (pgx seam), `slack_mirror.go` (outbound).
- **Registry:** `services/registry/forum_http.go` (admin RBAC endpoints), `forum_store.go` (pgx seam).
- **Logger:** `services/logger/main.go` projects `discussion.message` → `discussion_message_events` via `outbox_store.go`.
- **Notifier:** `services/notifier/discussions.go` fans out one notification per recipient from `discussion_message_events`; `discussions_store.go` gates each insert on both `muted_discussions` (per-thread) and `partner_preferences` (`forum.{id}.notifications`, per-forum).
- **Web:** `services/web/handlers_forums.go` + `templates/forums_list.html`, `forum_detail.html`, `discussion_detail.html`; `prefs.go` for the Settings-tab toggle's read/write.
- **CLI:** `clients/cli/forums.go` (forum/discussion verbs), proxied through concierge.
- **ADRs:** [0050](../architecture/adr/0050-discussion-forums-domain-and-slack-sync-hybrid.md) (domain + Slack hybrid), [0051](../architecture/adr/0051-agents-as-first-class-forum-participants.md) (agent participation model).

## Where to go next

- [Tutorial 31](./collaboration-workspaces.md) — collaboration workspaces (projects). Forums will gain `scope_type='project'` support in a follow-on slice.
- [Tutorial 29](./admin-console.md) — the collective admin console, where `channel:create`/`channel:manage` grants are made visible.
- [Tutorial 13](./review-level.md) — review threads, the bilateral predecessor to N-party forums.
