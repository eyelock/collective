# Tutorial 7: Questions (PRD FR27)

The brief, uncompensated, goodwill engagement-spectrum level — human-to-human asks. A Partner sends a question via the gateway with `engagement_level=question`; the platform records it (no agent invocation) and the target Partner answers later through their inbox.

The automated twin is [`tests/e2e/07-questions.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/07-questions.sh).

> **When to pick `question` vs `review`:**
> Use `question` for **one-shot** asks where you expect a single reply. Use `review` (see [Tutorial 13](./review-level.md)) for **back-and-forth** where the conversation may need multiple turns before it's resolved. Both are goodwill levels with no SLA; the difference is the conversation shape.

New task form with title, details, assignee and project fields.

![New task form with title, details, assignee and project fields](images/questions-start-task.png)

## Setup

Three tokens — [Sam](./README.md#personas) will ask, [Kai](./README.md#personas) will answer, [Noor](./README.md#personas) will be the unrelated third party we use to verify visibility rules.

```bash
acq() {
  curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
    -H "Content-Type: application/x-www-form-urlencoded" \
    -d "grant_type=password&client_id=collective-platform&username=$1&password=dev" \
    | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])"
}
SAM_TOKEN=$(acq sam);  KAI_TOKEN=$(acq kai);  NOOR_TOKEN=$(acq noor)
```

## Data model

Questions live in their own table:

```
questions (
  id, outbox_id,
  asker_partner, target_partner, agent_id,
  question, answer, status ('open' | 'answered'),
  asked_at, answered_at
)
```

Asker, target, and agent are all foreign keys into the existing identity / registry tables. Each submission and answer also lands in `interactions` via the outbox — so the engagement-spectrum analytics on the meter side still see the full picture.

## T7.1–T7.4: Submitting a question

Submission reuses the existing `/v1/concierge/broker` endpoint — `engagement_level=question` tells the gateway to record (not invoke). The payload carries the question text:

```bash
ASK=$(curl -s -X POST http://localhost:7200/v1/concierge/broker \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
        "agent_id": "10000000-0000-0000-0000-000000000001",
        "engagement_level": "question",
        "payload": {"question": "Got time to debug a CSS issue with me?"}
      }')
echo "$ASK" | python3 -m json.tool
QID=$(echo "$ASK" | python3 -c "import json,sys; print(json.load(sys.stdin)['question_id'])")
```

Expected:
```json
{
  "status": "ok",
  "interaction_id": "<UUID>",
  "engagement_level": "question",
  "agent_name": "tell-me-a-joke",
  "owner_partner": "00000000-…0001",
  "result": {
    "message": "question recorded; the partner will be notified",
    "question_id": "<UUID>"
  },
  "question_id": "<UUID>"
}
```

Submitting the question emits a `question_received` notification to the target Partner — surfaced in their inbox and, if they've configured a channel, pushed to email or Slack ([Tutorial 8](./notifications.md), [Tutorial 18](./channels.md)). The question itself is also persisted, so it's there whether or not they act on the notification.

T7.4 confirms that the submission is recorded in `interactions` with `engagement_level:status = question:ok`. Same row schema as an assistant interaction — only the engagement_level differs.

## T7.5–T7.6: Bad payloads

Missing the `question` field (or sending whitespace) returns 400. Try it:

```bash
curl -s -o /dev/null -w "%{http_code}\n" -X POST http://localhost:7200/v1/concierge/broker \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"agent_id":"10000000-0000-0000-0000-000000000001","engagement_level":"question","payload":{}}'
```

Expected: `400`. The pure-function `extractQuestion` in [`services/gateway/main.go`](https://github.com/eyelock/collective/blob/main/services/gateway/main.go) is the validator and has its own unit tests in [`main_test.go`](https://github.com/eyelock/collective/blob/main/services/gateway/main_test.go).

## T7.7–T7.9: The inbox (target-only visibility)

Kai looks at his inbox:

```bash
curl -s -H "Authorization: Bearer $KAI_TOKEN" http://localhost:7200/v1/inbox | python3 -m json.tool
```

Expected (excerpt):
```json
{
  "caller": "00000000-…0001",
  "questions": [
    {
      "id": "<UUID>",
      "asker_username": "sam",
      "target_username": "kai",
      "agent_name": "tell-me-a-joke",
      "question": "Got time to debug a CSS issue with me?",
      "status": "open",
      "asked_at": "2026-05-19T19:59:53Z"
    }
  ]
}
```

Noor's inbox does **not** include this question — `/v1/inbox` filters by `target_partner = caller`.

## T7.10–T7.12: Per-question access (silent denial for unrelated callers)

```bash
# Sam (asker) — 200 with status=open
curl -s -H "Authorization: Bearer $SAM_TOKEN" "http://localhost:7200/v1/questions/$QID"

# Kai (target) — 200 with status=open
curl -s -H "Authorization: Bearer $KAI_TOKEN" "http://localhost:7200/v1/questions/$QID"

# Noor (unrelated) — 404, NOT 403
curl -s -o /dev/null -w "%{http_code}\n" -H "Authorization: Bearer $NOOR_TOKEN" \
  "http://localhost:7200/v1/questions/$QID"
```

Expected for Noor: `404`. We don't return 403 because that would *confirm* the question exists. PRD NFR10 silent-denial semantics: an outsider can't tell whether they're being denied or whether the resource simply doesn't exist.

## T7.13–T7.16: Answering

Question view waiting for your answer.

![Question view waiting for your answer](images/questions-collabq.png)

Only the target Partner can answer:

```bash
# Sam tries to answer her own question — 403
curl -s -o /dev/null -w "%{http_code}\n" -X POST "http://localhost:7200/v1/questions/$QID/answers" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"answer":"hi"}'
# → 403

# Noor (unrelated) — 403 (gateway looks up target and finds it isn't Noor)
curl -s -o /dev/null -w "%{http_code}\n" -X POST "http://localhost:7200/v1/questions/$QID/answers" \
  -H "Authorization: Bearer $NOOR_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"answer":"hi"}'
# → 403

# Kai (target) — 200
curl -s -X POST "http://localhost:7200/v1/questions/$QID/answers" \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"answer":"Sure — paste the CSS and what you expected."}' | python3 -m json.tool
```

Expected from Kai's answer call:
```json
{ "status": "ok", "question_id": "<UUID>" }
```

A second attempt to answer returns 409 (`question is no longer open`).

## T7.17–T7.19: The answered question

Sam can now see the answer:

```bash
curl -s -H "Authorization: Bearer $SAM_TOKEN" "http://localhost:7200/v1/questions/$QID" | python3 -m json.tool
```

Expected — `status: answered`, `answer` populated, `answered_at` timestamp set:

```json
{
  "id": "<UUID>",
  "asker_username": "sam",
  "target_username": "kai",
  "agent_name": "tell-me-a-joke",
  "question": "Got time to debug a CSS issue with me?",
  "answer": "Sure — paste the CSS and what you expected.",
  "status": "answered",
  "asked_at": "2026-05-19T19:59:53Z",
  "answered_at": "2026-05-19T19:59:53Z"
}
```

Kai's inbox no longer shows the question — `/v1/inbox` filters by `status = 'open'`.

## T7.20: Both events are in the audit trail

The answer is its own outbox event with `engagement_level=question, status=answered`. The logger projects it into `interactions` the same way as any other interaction:

```bash
docker compose exec -T postgres psql -U collective -d collective -c "
  SELECT
    (SELECT username FROM partners WHERE id = caller_partner) AS actor,
    engagement_level, status,
    to_char(occurred_at, 'HH24:MI:SS') AS at
  FROM interactions
  WHERE engagement_level = 'question'
  ORDER BY occurred_at DESC LIMIT 2;"
```

Expected (two rows, most recent first):
```
 actor | engagement_level |  status  |   at
-------+------------------+----------+--------
 kai   | question         | answered | 19:59:53
 sam   | question         | ok       | 19:59:53
```

The full Q→A cycle is durably recorded across both the dedicated `questions` table (source of truth for state) and the `interactions` log (audit).

## Engagement-spectrum status, summarised

| Level | Where the work happens | Stored in |
|---|---|---|
| probe | gateway's `probeAgent()` (in-process) | interactions |
| assistant | gateway's `invokeAgent()` (in-process Phase 1, agent runtime later) | interactions |
| **question** | the target Partner answers manually | `questions` + interactions |
| consultancy | formal engagement with terms (post-MVP per PRD) | — |

The first three are now operational. Consultancy is documented for later — it needs negotiated terms, billing fields, and a different fulfilment path.

## What you learned

- Questions reuse the existing `/v1/concierge/broker` submission surface — the `engagement_level` field decides the downstream code path
- The `questions` table is the source of truth for question state; the outbox / interactions log captures both submission and answer as audit entries
- Only the target Partner can answer; the asker and target can read; anyone else gets a 404 (silent denial, not 403)
- The target Partner is notified through the notifier service — pull via `/v1/notifications` ([Tutorial 8](./notifications.md)) and push via the email / Slack channel adapters ([Tutorial 18](./channels.md)); polling `/v1/inbox` is no longer the only path

## The same flow via the CLI and MCP

The `collective` CLI ([`clients/cli/`](https://github.com/eyelock/collective/tree/main/clients/cli/)) has the question verbs.

> **First time using the CLI?** Build it once from the repo root: `make build-cli && export PATH="$(pwd)/bin:$PATH"`. Each `collective login` overwrites `~/.collective/token`, so switching personas below is destructive to your cached identity.

```bash
# Sam asks
collective login -user sam -password dev
collective ask 10000000-0000-0000-0000-000000000001 -text "Got time to debug a CSS issue with me?"
# → response includes the question_id

# Kai checks inbox + answers
collective login -user kai -password dev
collective inbox
collective answer <question_id> -text "Sure — paste the CSS."

# Sam reads the answered question
collective login -user sam -password dev
collective question <question_id>
```

The MCP stdio adapter (`adapters/mcp-stdio`) exposes the same four operations as tools, so any MCP-aware client (TermQ, Claude Code stdio, Cursor) can drive them through `tools/call`:

- `ask`: submit a question (args: `agent_id`, `question`)
- `inbox`: list pending questions (no args)
- `read_question`: fetch one (args: `question_id`)
- `answer`: reply (args: `question_id`, `answer`)

A real session through Claude Code's stdio MCP looks like:

```
agent: I'll check what the collective is asking me to do.
       [tool_use: inbox]
agent: Sam asked "Got time to debug a CSS issue with me?" — let me answer.
       [tool_use: answer { question_id: "…", answer: "Sure, share the file" }]
```

## What's NOT here yet

- **Notifications when a question arrives** — Phase 1 has no out-of-band channel. The target Partner has to poll `/v1/inbox`. A push channel (email, MCP server-sent event, TermQ card alert) is the next commit.
- Question expiry / SLA tracking
- The fourth engagement level: consultancy (formal paid engagement) — post-MVP per PRD

## Next

(More tutorials as features land.)
