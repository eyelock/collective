# Tutorial 11: Workspace Management

Every Partner owns a workspace — it's where their agents live and where per-agent ACLs are managed. This tutorial walks through the workspace HTTP surface end-to-end as Sam, with Kai and Noor as the other actors. By the end you'll have created a new agent, granted and revoked access live (no service restart), and added a co-admin who can edit ACLs but cannot transfer ownership.

The automated twin is [`tests/e2e/11-workspace-management.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/11-workspace-management.sh).

Workspace settings, Details tab.

![Workspace settings, Details tab](images/workspace-management-settings-details.png)

Workspace members page with the Add a member form.

![Workspace members page with the Add a member form](images/workspace-management-members.png)

Workspace settings, Danger zone with transfer and delete.

![Workspace settings, Danger zone with transfer and delete](images/workspace-management-settings-danger.png)

New agent wizard, step 1 Identify.

![New agent wizard, step 1 Identify](images/workspace-management-wizard.png)

## Setup

The full stack must be running. See the [Tutorials README](./README.md#prerequisites). All commands below assume:

- Keycloak realm `collective` on `:8080` (with users `kai`, `noor`, `sam`)
- Registry on `:7101`, Gateway on `:7100`
- Postgres on `:5432`

Phase 2 enforces **one workspace per Partner per collective**. Each of the three seeded personas (kai, noor, sam) already owns a workspace whose `slug` matches their username. We'll work with `sam`'s in this tutorial.

```bash
SAM_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=sam&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")

SAM_ID="00000000-0000-0000-0000-000000000003"
KAI_ID="00000000-0000-0000-0000-000000000001"
NOOR_ID="00000000-0000-0000-0000-000000000002"
SAM_WS="sam"
```

## T11.1: List visible workspaces

Sam sees workspaces he holds a role on, plus any public workspace in the same collective.

```bash
curl -s "http://localhost:7101/v1/workspaces?collective_id=c0&caller=$SAM_ID" | python3 -m json.tool
```

Expected: at least one entry with `slug: "sam"` and `my_role: "workspace.owner"`. Other personas' workspaces are *not* listed because they're private and Sam holds no role on them.

## T11.2: Workspace detail

```bash
curl -s "http://localhost:7101/v1/workspaces/$SAM_WS?collective_id=c0&caller=$SAM_ID" | python3 -m json.tool
```

Expected: `owner_username: "sam"`, `public: false`.

## T11.3: Create a new agent in the workspace

We'll create a placeholder "review-my-css" agent. Phase 2 fail-closes on ACLs — new agents start with an empty ACL set, so nobody (except the workspace owner via override) can call them.

```bash
RESP=$(curl -s -X POST -H 'Content-Type: application/json' \
  -d '{"name":"review-my-css","description":"CSS layout reviews","classification":"assistant","response_field":"review"}' \
  "http://localhost:7101/v1/workspaces/$SAM_WS/agents?collective_id=c0&caller=$SAM_ID")
echo "$RESP" | python3 -m json.tool
AGENT_ID=$(echo "$RESP" | python3 -c "import json,sys; print(json.load(sys.stdin)['agent_id'])")
echo "AGENT_ID=$AGENT_ID"
```

Expected: `{ "status": "ok", "agent_id": "<uuid>" }`.

## T11.4: New agent's ACL set is empty (fail-closed)

```bash
curl -s "http://localhost:7101/v1/agents/$AGENT_ID/acls?collective_id=c0&caller=$SAM_ID" | python3 -m json.tool
```

Expected: `{ "agent_id": "...", "acls": [] }`.

## T11.5: Kai cannot call the new agent

```bash
KAI_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=kai&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")

curl -s -o /dev/null -w "%{http_code}\n" -X POST \
  -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$AGENT_ID\"}" http://localhost:7100/v1/interactions
```

Expected: `403`. No ACL row matches Kai's request → default deny.

## T11.6: Sam grants Kai full access

Atomic replace: send the whole desired ACL set. The handler also emits an `acl.changed` outbox event in the same transaction.

```bash
curl -s -X PUT -H 'Content-Type: application/json' \
  -d "{\"acls\":[{\"subject\":\"partner:$KAI_ID\",\"level\":\"full\"}],\"reason\":\"tutorial T11.6\"}" \
  "http://localhost:7101/v1/agents/$AGENT_ID/acls?collective_id=c0&caller=$SAM_ID" | python3 -m json.tool
```

Expected: `{ "status": "ok", "agent_id": "...", "count": 1 }`.

## T11.7: Kai can now call the agent

```bash
curl -s -o /dev/null -w "%{http_code}\n" -X POST \
  -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$AGENT_ID\"}" http://localhost:7100/v1/interactions
```

Expected: `200`.

## T11.8: Sam revokes Kai (empty ACL set)

```bash
curl -s -X PUT -H 'Content-Type: application/json' \
  -d '{"acls":[],"reason":"tutorial T11.8"}' \
  "http://localhost:7101/v1/agents/$AGENT_ID/acls?collective_id=c0&caller=$SAM_ID" | python3 -m json.tool
```

## T11.9: Kai's next call returns 403 — no service restart

The gateway reads ACLs live from the registry on every interaction in Phase 2. C2 will add a gateway-side cache invalidated by the `acl.changed` event so this property survives at scale.

```bash
curl -s -o /dev/null -w "%{http_code}\n" -X POST \
  -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$AGENT_ID\"}" http://localhost:7100/v1/interactions
```

Expected: `403`. No restart, no token refresh, no cache flush command.

## T11.10: Sam grants Noor co-admin on his workspace

Members are `role_assignments` rows with `scope_type='workspace'`. Phase 2 ships two seeded roles: `workspace.owner` and `workspace.co_admin`.

```bash
curl -s -X POST -H 'Content-Type: application/json' \
  -d '{"username":"noor","role_slug":"workspace.co_admin"}' \
  "http://localhost:7101/v1/workspaces/$SAM_WS/members?collective_id=c0&caller=$SAM_ID" | python3 -m json.tool
```

## T11.11: Noor can edit the agent's ACLs

```bash
curl -s -X PUT -H 'Content-Type: application/json' \
  -d "{\"acls\":[{\"subject\":\"partner:$NOOR_ID\",\"level\":\"full\"}]}" \
  "http://localhost:7101/v1/agents/$AGENT_ID/acls?collective_id=c0&caller=$NOOR_ID" | python3 -m json.tool
```

Expected: `{ "status": "ok", ... }`. The `agent:acl_edit` permission is granted by both `workspace.owner` and `workspace.co_admin`.

## T11.12: Noor cannot transfer Sam's workspace (403)

The `workspace:transfer` permission belongs only to `workspace.owner`. Co-admins are deliberately blocked from changing ownership.

```bash
curl -s -o /dev/null -w "%{http_code}\n" -X POST -H 'Content-Type: application/json' \
  -d '{"new_owner_username":"kai"}' \
  "http://localhost:7101/v1/workspaces/$SAM_WS/transfer?collective_id=c0&caller=$NOOR_ID"
```

Expected: `403`.

## T11.13: Members list shows the current roles

```bash
curl -s "http://localhost:7101/v1/workspaces/$SAM_WS/members?collective_id=c0&caller=$SAM_ID" | python3 -m json.tool
```

Expected: Sam as `workspace.owner`, Noor as `workspace.co_admin`.

## The same flow via the CLI

The `collective` CLI mirrors every endpoint. Build it once: `make build-cli && export PATH="$(pwd)/bin:$PATH"`.

```bash
collective login -user sam -password dev

collective workspace list
collective workspace show

collective workspace agent create -name review-my-css -classification assistant -response-field review
collective workspace agent list
collective workspace agent acl review-my-css show
collective workspace agent acl review-my-css set "partner:$KAI_ID" full -reason "grant from CLI"
collective workspace agent acl review-my-css set "partner:$KAI_ID" denied -reason "revoke from CLI"

collective workspace member list
collective workspace member add noor -role workspace.co_admin
```

## Going further — transfer + delete (destructive)

These flows mutate seeded state. To keep your dev DB clean for the other tutorials, run `make clean && make dev` afterwards to restore the seed.

### Transfer ownership to Noor

```bash
curl -s -X POST -H 'Content-Type: application/json' \
  -d '{"new_owner_username":"noor"}' \
  "http://localhost:7101/v1/workspaces/$SAM_WS/transfer?collective_id=c0&caller=$SAM_ID" | python3 -m json.tool
```

After transfer:
- Noor holds `workspace.owner` on the `sam` workspace (the slug doesn't change automatically)
- Sam is demoted to `workspace.co_admin` (kept as a member so existing references survive)

### Attempt to delete — refused due to recent activity

By default the registry refuses to delete a workspace with any interaction in the last 30 days. Pass `?force=true` to override.

```bash
# Refused (409)
curl -s -o /dev/null -w "%{http_code}\n" -X DELETE \
  "http://localhost:7101/v1/workspaces/$SAM_WS?collective_id=c0&caller=$NOOR_ID"

# Forced: skips the activity check. Still refused (409) while the workspace has agents
curl -s -X DELETE \
  "http://localhost:7101/v1/workspaces/$SAM_WS?collective_id=c0&caller=$NOOR_ID&force=true" | python3 -m json.tool
```

After delete: every `role_assignments` row scoped to this workspace is removed. Agents are not removed with it: a workspace that still has agents, agent drafts or integrations is refused with a 409 that says which, and `force=true` does not override that.

## What you've now seen end-to-end

- Workspaces are the **scope** for both agents and per-agent ACLs
- Fail-closed default — new agents start with empty ACL sets; nobody can call them until the owner explicitly grants access
- ACL changes take effect on the next interaction with **no service restart**
- The seeded Phase 2 roles (`workspace.owner`, `workspace.co_admin`) hold cleanly defined permission boundaries — co-admins edit ACLs but cannot transfer or delete
- The complete surface is available through HTTP, CLI, and the web UI ([Tutorial 14](./web-ui.md)) — all three speak the same endpoints

## What's NOT here yet

- ACL change history / audit trail (C2)
- Live preview of "what would change if I save this ACL set?" (C2)
- htmx UI for any of this (C2 / C3)
- Multi-workspace per Partner (Phase 3)
- Workspace creation through onboarding flow (Phase 2 Wave 3)
