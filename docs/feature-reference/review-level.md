# Tutorial 13: Review Engagement Level

`engagement_level=review` is Wave 1 C3's contribution to the engagement spectrum — multi-turn, threaded, lighter than consultancy. Both parties can post any number of turns until someone resolves it. This tutorial parallels [Tutorial 7](./questions.md) (one-shot questions) with a multi-turn twist.

The automated twin is [`tests/e2e/13-review-level.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/13-review-level.sh).

Open review with Resolve and Propose a consultancy from this thread.

![Open review with Resolve and Propose a consultancy from this thread](images/review-level-collabr.png)

## Setup

```bash
SAM_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=sam&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")
KAI_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=kai&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")
NOOR_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=noor&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")

# Kai's own copy of tell-me-a-joke (the collective owns the seeded template)
JOKE_ID=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7101/v1/workspaces/kai/agents?collective_id=c0" \
  | python3 -c "import json,sys; print(next(a['agent_id'] for a in json.load(sys.stdin)['agents'] if a['name']=='tell-me-a-joke'))")
```

## T13.1–T13.3: Opening a review

```bash
RESP=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"review\",\"payload\":{\"topic\":\"Walk me through this\",\"text\":\"opening turn body\"}}" \
  http://localhost:7100/v1/interactions)
echo "$RESP" | python3 -m json.tool
TID=$(echo "$RESP" | python3 -c "import json,sys; print(json.load(sys.stdin)['thread_id'])")
```

Expected: `status: "ok"`, a `thread_id` UUID, plus a `turn_id` for the opening turn. Behind the scenes the gateway inserts one row each into `review_threads`, `review_turns`, and `outbox_events` in a single transaction.

## T13.4: Kai's inbox shows the review

Allow ~1s for the notifier's 500ms tick.

```bash
sleep 2
curl -s -H "Authorization: Bearer $KAI_TOKEN" http://localhost:7100/v1/notifications | python3 -m json.tool
```

Expected — a `review_opened` notification with the thread's topic as the preview and `subject_id` equal to `$TID`. Same column as for `question_*` notifications (renamed from `question_id` in Wave 1 C3 so reviews and questions share the table).

## T13.5–T13.6: Kai replies; Sam gets notified

```bash
curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"review\",\"payload\":{\"thread_id\":\"$TID\",\"text\":\"share the parent's display + align-items\"}}" \
  http://localhost:7100/v1/interactions

sleep 2
curl -s -H "Authorization: Bearer $SAM_TOKEN" http://localhost:7100/v1/notifications | python3 -m json.tool
```

Expected — Sam's most recent notification is `review_turn` with `subject_id == $TID` and `preview` containing the first ~200 chars of Kai's reply body. The notifier always pings the **other** party, never the author.

## T13.7: Sam replies again — third turn

Both parties can post any number of turns while the thread is open.

```bash
curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"review\",\"payload\":{\"thread_id\":\"$TID\",\"text\":\"display:flex; align-items: center;\"}}" \
  http://localhost:7100/v1/interactions
```

## T13.8–T13.9: Non-participants are denied

```bash
# Noor fetches → silent 404
curl -s -o /dev/null -w "%{http_code}\n" -H "Authorization: Bearer $NOOR_TOKEN" "http://localhost:7100/v1/reviews/$TID"

# Noor tries to post a turn → 403
curl -s -o /dev/null -w "%{http_code}\n" -X POST -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"review\",\"payload\":{\"thread_id\":\"$TID\",\"text\":\"sneaking in\"}}" \
  http://localhost:7100/v1/interactions
```

Expected: `404` then `403`. The fetch is a *silent* 404 — we don't leak existence of the thread to non-participants. The post is `403` (the existence of the thread isn't a secret to anyone trying to *send to it*).

## T13.10–T13.11: Resolving the thread

Either party can resolve. Once resolved, no further turns are accepted.

```bash
curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" "http://localhost:7100/v1/reviews/$TID/resolve" | python3 -m json.tool

# Post-after-resolve → 409
curl -s -o /dev/null -w "%{http_code}\n" -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"review\",\"payload\":{\"thread_id\":\"$TID\",\"text\":\"oops\"}}" \
  http://localhost:7100/v1/interactions
```

Expected: resolve returns `200`; the post-after-resolve returns `409 Conflict` with `reason: "thread is resolved"`.

## T13.12–T13.13: The trail in interactions + usage

```bash
sleep 2  # let the logger project the last events
docker compose exec -T postgres psql -U collective -d collective -c "
SELECT engagement_level, status, COUNT(*)
FROM interactions
WHERE response_payload::text LIKE '%$TID%'
GROUP BY engagement_level, status
ORDER BY status;"
```

Expected — rows for `engagement_level=review`:
- `status=opened` × 1   (the first turn)
- `status=turn`   × N   (subsequent turns)
- `status=resolved` × 1 (the closing event)

Each turn metered as one interaction → `usage_aggregates` gets one row per (caller, agent, day, status) bucket. Use `make usage` or query directly to see the rollup.

## The same flow via the CLI

The CLI mirrors the HTTP API.

```bash
collective login -user sam -password dev
collective review start -agent "$JOKE_ID" \
  -topic "deep dive on CSS centering" \
  -text "I've been stuck for an hour..."

# Capture the thread_id from the response, then:
collective review reply -thread <thread_id> -text "tried flex centering yet?"
collective review list
collective review list -status open
collective review show <thread_id>
collective review resolve <thread_id>
```

Flag-first (`-agent`, `-thread`) is the calling convention — Go's stdlib `flag` parser stops at the first positional arg, so we name everything that's needed.

## Consultancy — intent capture (now a full level)

The fourth engagement level, `consultancy`, began as **intent capture** in Phase 2: when a Partner reaches for consultancy, they describe their use case and the gesture is stored. As of Phase 3 it's a real engagement level (propose → accept/decline → multi-turn → resolve) — see **[Tutorial 30](./consultancy-level.md)**. The intent-capture verb below still exists as the demand front door.

```bash
collective consultancy-intent submit \
  -agent "$JOKE_ID" \
  -use-case "deep architectural review of an LLM agent" \
  -value "actionable refactor plan"
```

Rows land in `consultancy_intent` and inform Phase 3 scope. No agent invocation, no billing event.

## Engagement spectrum after Phase 2

```
probe  →  assistant  →  question  →  review  →  consultancy
 ──────────────────────────────────  ─────────  ────────────
       Phase 1 (shipped)             Phase 2     Phase 3 (Tutorial 30)
```

## What you've now seen end-to-end

- Reviews are **multi-turn, threaded** human-to-human conversations grounded in a specific agent context
- The platform owns the conversation — both parties can author turns, both can resolve
- Each turn is metered as its own interaction (`engagement_level=review`) → analytics are coherent
- Notifications go to the **other party** on every turn; idempotent via `(recipient, type, subject_id)`
- Non-participants get a silent 404 on read, an explicit 403 on write
- Resolved threads reject further turns with 409; expired threads (after 30 days of inactivity) are flipped silently by the notifier's expiry tick

## What's NOT here yet

The htmx thread-view UI has since shipped — open, reply to, and resolve threads from the web inbox ([Tutorial 14](./web-ui.md)). Still ahead:

- Attachments in turns — text-only today
- Cross-collective reviews — Phase 3 (federation)
- Anonymous reviews — both parties always identified
- Consultancy is now a full engagement level — see [Tutorial 30](./consultancy-level.md)
