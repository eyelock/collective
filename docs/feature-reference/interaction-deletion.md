# Tutorial 35: Interaction History Deletion (FR76) + Data Export (#326)

EU AI Act Art. 22 and GDPR Art. 17 give users the right to erasure of their personal data; GDPR Art. 20 gives them the right to a portable copy of it. This chapter covers both data-rights actions on the Data & Privacy surface: FR76 (deletion, below) and #326 (export, further down).

The automated twin is [`tests/e2e/35-interaction-deletion.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/35-interaction-deletion.sh).

## What gets deleted

A deletion request with scope `interaction_history` removes three things in a single transaction:

| Table | What is deleted |
|---|---|
| `interactions` | All rows where `caller_partner = you` in your collective |
| `outbox_events` | The write-ahead log entries that backed those interactions |
| `usage_aggregates` | All day-grain usage rollup rows where `caller_partner = you` |

Review threads, consultancy engagements, and forum posts survive — the deletion targets the raw interaction projection, not the multi-turn artefacts built on top of it.

## Setup

```bash
SAM_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=sam&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")
```

## T35.1–T35.2: Make some history, then request deletion

```bash
# Make an interaction (so there is history to delete).
curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"agent_id":"10000000-0000-0000-0000-000000000001","engagement_level":"assistant","payload":{"text":"hello"}}' \
  http://localhost:7100/v1/interactions
sleep 2

# Submit the deletion request.
curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"scope":"interaction_history"}' \
  http://localhost:7101/v1/partners/sam/deletion-requests | python3 -m json.tool
```

Expected: `{"id":"<uuid>","status":"pending"}`. The request is queued.

## T35.3: Check your requests

```bash
curl -s -H "Authorization: Bearer $SAM_TOKEN" \
  http://localhost:7101/v1/partners/sam/deletion-requests | python3 -m json.tool
```

## T35.4–T35.7: Worker processes the request

The registry background worker polls every 3 seconds. Within a few seconds:

```bash
sleep 5
docker compose exec -T postgres psql -U collective -d collective -c "
SELECT status, deleted_count, processed_at FROM deletion_requests ORDER BY requested_at DESC LIMIT 1;"

# Verify the interactions are gone.
docker compose exec -T postgres psql -U collective -d collective -c "
SELECT COUNT(*) AS remaining FROM interactions
WHERE caller_partner = '00000000-0000-0000-0000-000000000003';"
```

Expected: `status = completed`, `deleted_count >= 1`, remaining interactions = 0.

## Via the web UI

Data and Privacy tab: consent preferences, history deletion and data export.

![Data and Privacy tab: consent preferences, history deletion and data export](images/interaction-deletion-datatab.png)

The **Data & Privacy** tab on your profile (`/profile#data`) provides:
- A description of what the deletion covers
- A confirmation-guarded submit button
- A table of your previous deletion requests and their status (completed / failed / pending)

## What's NOT deleted

- Your **profile**, workspace memberships, agents, ACLs — only interaction history
- **Review threads**, **consultancy engagements**, **forum posts** — multi-turn artefacts survive
- **Demand signals** — covered by separate ADR-0035 retention policy
- **Billing aggregates** already materialised before the delete — removing source rows does not retroactively adjust historical billing

## What's NOT here yet

- Scope extensions: agent ownership records, channel delivery logs, demand signals
- Scheduled / recurring deletion preferences

---

## Data export (GDPR Art. 20, #326)

The Data & Privacy surface's second data-rights action: a member can download a
machine-readable archive of everything the platform holds about them. Unlike
deletion, export is additive and read-only — nothing is removed.

### What's in the archive

The archive is a zip with one JSON file per domain, so it's genuinely
navigable rather than a raw SQL dump:

| File | Contents |
|---|---|
| `interactions.json` | Every interaction where you were the asker or the owning agent's operator — question/answer, agent, engagement level, timestamp |
| `profile.json` | Your partner record + contractor profile (availability, skills, contact, bio) |
| `usage.json` | Your `usage_aggregates` day-grain rollups plus your `llm_usage` rows (vendor/model/tokens/cost) |
| `consents.json` | Your current processing-basis grants (mirrors the Data & Privacy consent panel) |
| `acl_history.json` | Your current role assignments, your current agent ACL grants (where you are the subject), and the historical `acl_changes` rows that named you |

Every query is scoped by your own partner id — see `services/gateway/data_export_store.go`, every `Gather*` method.

### Delivery is async

Requesting an export queues a background job (mirrors FR76's queue-then-poll
shape, but reuses the gateway's River job runner — the same one that drives
Silver/Gold skill evals). You're notified via the normal notification pipeline
when the archive is ready, then you download it.

```bash
# Queue the export.
curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" \
  http://localhost:7100/v1/me/data-export | python3 -m json.tool
# {"id":"<uuid>","status":"pending"}

# Poll for completion (the token IS the id — opaque, unguessable).
curl -s -H "Authorization: Bearer $SAM_TOKEN" \
  http://localhost:7100/v1/me/data-export | python3 -m json.tool

# Once status=completed, download.
curl -s -H "Authorization: Bearer $SAM_TOKEN" \
  http://localhost:7100/v1/me/data-export/<id>/download -o export.zip
unzip -l export.zip
```

### Ownership + expiry

- The download endpoint re-verifies `job.partner_id == authenticated caller`
  on every request, in addition to the token itself being unguessable — a
  wrong caller presenting someone else's real token gets a 404 (not 403, so
  existence isn't leaked either).
- Archives expire 7 days after completion (`dataExportTTL`,
  `services/gateway/data_export.go`); an hourly River periodic job
  (`DataExportCleanupWorker`) deletes rows and blobs past `expires_at`.

### Via the web UI

Both the standalone **Data & Privacy** page (`/privacy`) and the **Data &
Privacy** tab on `/profile` show a "Request my data export" button next to the
deletion action, and a table of your past export requests with a Download
link once each is `completed`.

### What's NOT here yet

- Selective export (choosing a subset of domains)
- A synchronous small-archive fast path (every export goes through the queue, even a brand-new account with almost no data)
