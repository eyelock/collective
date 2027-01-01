# Tutorial 12: Permission Changes Are Live

The flagship demonstration of Wave 1 C2: **an ACL change takes effect on the next interaction with no service restart.** We'll walk through the round-trip in real time — see Sam allowed, deny him in one PUT, watch his next call fail, then restore. Throughout, the new C2 visibility surfaces (preview, effective ACL, audit history, live test) make the security model demonstrable rather than opaque.

The automated twin is [`tests/e2e/12-permission-changes-live.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/12-permission-changes-live.sh).

Agent Permissions tab showing current ACLs and effective access for each member.

![Agent Permissions tab showing current ACLs and effective access for each member](images/permission-changes-live-agent-permissions.png)

Permissions tab: current ACLs, effective access, change history, ACL editor, preview and member access check.

![Permissions tab: current ACLs, effective access, change history, ACL editor, preview and member access check](images/permission-changes-live-acl-preview.png)

Collective admin audit of recent ACL changes.

![Collective admin audit of recent ACL changes](images/permission-changes-live-admin-audit.png)

## Setup

```bash
KAI_ID="00000000-0000-0000-0000-000000000001"
SAM_ID="00000000-0000-0000-0000-000000000003"
SAM_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=sam&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")
KAI_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=kai&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")

# Kai's own copy of tell-me-a-joke (the collective owns the seeded template)
JOKE_ID=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7101/v1/workspaces/kai/agents?collective_id=c0" \
  | python3 -c "import json,sys; print(next(a['agent_id'] for a in json.load(sys.stdin)['agents'] if a['name']=='tell-me-a-joke'))")
```

If you've been experimenting with `tell-me-a-joke` ACLs already, restore the baseline so the tutorial starts from `open=full`:

```bash
curl -s -H "Authorization: Bearer $KAI_TOKEN" -X PUT -H 'Content-Type: application/json' \
  -d '{"acls":[{"subject":"open","level":"full"}]}' \
  "http://localhost:7101/v1/agents/$JOKE_ID/acls?collective_id=c0" > /dev/null
```

## T12.1: Baseline — Sam calls tell-me-a-joke → 200

```bash
curl -s -o /dev/null -w "%{http_code}\n" -X POST \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\"}" http://localhost:7100/v1/interactions
```

Expected: `200`.

## T12.2: Effective ACL — see who's allowed and why

The new `acls/effective` endpoint projects the current ACL state across every Partner in the collective.

```bash
curl -s -H "Authorization: Bearer $KAI_TOKEN" "http://localhost:7101/v1/agents/$JOKE_ID/acls/effective?collective_id=c0" | python3 -m json.tool
```

Expected — every Partner gets `allowed: true`. Kai is `level: owner` via the owner override; Noor and Sam are `level: full` via `open full`. The `reason` field on each row tells you which resolution rule won.

## T12.3: Preview the denying change — see what would change

Before saving, use `acls/preview` to render exactly who'd be affected.

```bash
curl -s -H "Authorization: Bearer $KAI_TOKEN" -X POST -H 'Content-Type: application/json' \
  -d '{"acls":[{"subject":"open","level":"denied"}]}' \
  "http://localhost:7101/v1/agents/$JOKE_ID/acls/preview?collective_id=c0" | python3 -m json.tool
```

Expected: a `diff` array. Kai stays at `level: owner` (unchanged — owner override survives). Noor and Sam flip from `full → denied` with `changed: true` and `after_reason: "open deny"`. **No data has been changed yet** — this is a what-if query.

## T12.4: Apply the change — open=denied — with a reason

Reasons are optional but recommended; they're stored in `acl_changes` for audit.

```bash
curl -s -H "Authorization: Bearer $KAI_TOKEN" -X PUT -H 'Content-Type: application/json' \
  -d '{"acls":[{"subject":"open","level":"denied"}],"reason":"T12 lockdown"}' \
  "http://localhost:7101/v1/agents/$JOKE_ID/acls?collective_id=c0" | python3 -m json.tool
```

Expected: `{ "status": "ok", "agent_id": "...", "count": 1 }`.

## T12.5: Audit history shows the change with before/after snapshots

```bash
curl -s -H "Authorization: Bearer $KAI_TOKEN" "http://localhost:7101/v1/agents/$JOKE_ID/acls/history?collective_id=c0" | python3 -m json.tool
```

Expected: the most recent entry carries `reason: "T12 lockdown"`, `changed_by_username: "kai"`, a `before_snapshot` showing `{open: full}`, and an `after_snapshot` showing `{open: denied}`.

The `acl_changes` audit row was written in the **same transaction** as the ACL replace and the `acl.changed` outbox event — audit can never disagree with reality.

## T12.6: Sam's next call returns 403 — no service restart

No restart. No token refresh. No cache flush command.

```bash
curl -s -o /dev/null -w "%{http_code}\n" -X POST \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\"}" http://localhost:7100/v1/interactions
```

Expected: `403`. The gateway reads ACLs live from the registry on every interaction in Phase 2. A gateway-side cache would land later (invalidated by the `acl.changed` event), but the contract — "next interaction reflects the change" — holds today.

## T12.7: Live test confirms Sam would be denied + explains why

The decision-query variant of the gateway's hot path. Takes a username, returns the explained decision-path.

```bash
curl -s -H "Authorization: Bearer $KAI_TOKEN" -X POST -H 'Content-Type: application/json' \
  -d '{"caller_username":"sam"}' \
  "http://localhost:7101/v1/agents/$JOKE_ID/access/test?collective_id=c0" | python3 -m json.tool
```

Expected: `allowed: false`, `reason: "open deny"`, and a `path` array showing the resolution walk:

```
1. partner-specific ACL  matched=false  no partner:<caller> row in this agent's ACL set
2. owner override        matched=false  caller is not the agent's owner
3. open ACL              matched=true   subject=open level=denied
```

This is the **same evaluation** the gateway uses for real interactions — different endpoint, same code path, with the explanation attached.

## T12.8: Restore open=full — Sam's calls succeed again

```bash
curl -s -H "Authorization: Bearer $KAI_TOKEN" -X PUT -H 'Content-Type: application/json' \
  -d '{"acls":[{"subject":"open","level":"full"}],"reason":"T12 restore"}' \
  "http://localhost:7101/v1/agents/$JOKE_ID/acls?collective_id=c0" > /dev/null

curl -s -o /dev/null -w "%{http_code}\n" -X POST \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\"}" http://localhost:7100/v1/interactions
```

Expected: `200`. Same JWT, same Sam, just an ACL flipped back.

## The same flow via the CLI

```bash
collective login -user kai -password dev

# View / preview
collective workspace agent acl tell-me-a-joke effective
collective workspace agent acl tell-me-a-joke history
echo '{"acls":[{"subject":"open","level":"denied"}]}' | \
  collective workspace agent acl tell-me-a-joke preview -

# Live test
collective workspace agent access test tell-me-a-joke -caller sam

# Apply / revert (set works against current ACL set — fetch, modify, PUT)
collective workspace agent acl tell-me-a-joke set open denied -reason "CLI demo"
collective workspace agent acl tell-me-a-joke set open full
```

## What you've now seen end-to-end

- **The change is live.** Same JWT, same client, same everything — the gateway just sees the new ACL on the next call. No restart.
- **Preview before saving.** `acls/preview` shows exactly which Partners would be affected by a proposed change.
- **Audit is honest.** Every PUT writes one `acl_changes` row in the same transaction as the data change — there's no way for the audit to drift from reality.
- **Decisions are explainable.** `access/test` returns the same decision the gateway would make, with the resolution-path attached so you can see *which rule won*.

## What's NOT here yet

The htmx UI for these surfaces has since shipped — the ACL editor, preview, effective-ACL, and audit-history panels are live in the web UI ([Tutorial 14](./web-ui.md)). Still ahead:

- Notification to the Partner who lost or gained access (Phase 3)
- Time-bounded ACLs ("Sam has access until 2026-12-31") (Phase 3)
- Bulk preview across multiple agents (Phase 3)
