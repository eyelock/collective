# External integrations (Slack, GitHub Issues, GitHub Discussions, JIRA, S3)

External integrations give the Collective an **integration spine** (ADR-0066/ADR-0070): forums and tickets are the canonical record, and *bindings* mirror them out to — and accept events in from — external systems.

Spines page, Discuss tab.

![Spines page, Discuss tab](images/integrations-spines-discuss.png)

Spines page, Tasks tab.

![Spines page, Tasks tab](images/integrations-spines-tasks.png)

Integration identities tab.

![Integration identities tab](images/integrations-profile-integrations.png)

## One resource, two owner scopes

Since ADR-0086 every credentialed connection is one row in the `integrations` table — a named **instance** with an `owner_scope`. Since ADR-0097 the API matches: **one resource family (`/v1/integrations`), authorization derived from the loaded row's scope, never from the URL.**

| Owner scope | Who manages it | Encrypted under | Use case |
|---|---|---|---|
| `partner` (default) | The owning Partner only — anyone else's request is a silent 404 | the Partner's workspace key (ADR-0062) | Priya's firm Slack, Sam's GitHub org, Marcus's JIRA site |
| `collective` | `integration:manage` (registry-checked, ADR-0091) | the collective's key | A shared adapter the whole collective uses — a collective-owned GitHub org, a shared notification channel |

Bindings always reference an instance id — there is no adapter-type fallback.

## Supported adapters

| Adapter | Domain | Credential type | Notes |
|---|---|---|---|
| `slack` | Discuss | Bot token (PAT) | Outbound mirror + inbound events |
| `email` | Discuss | SMTP from env | No credentials stored |
| `github-discussions` | Discuss | PAT | GitHub GraphQL API; container = repo#category |
| `github-issues` | Track | PAT | GitHub REST API |
| `jira` | Track | OAuth 2.0 refresh token *or* API token with its account email | Atlassian Cloud REST API v3 |
| `github-repo` | Store | PAT | Backs github-repo stores (ADR-0079) |
| `s3` | Store | Endpoint + access/secret key | Backs s3 stores (ADR-0079) |

## Authorization

| Action | Who | Route |
|---|---|---|
| List instances | Any member (own rows; collective rows appear only for `integration:manage` holders) | `GET /v1/integrations` |
| Register an instance | Any member (partner scope) / `integration:manage` (collective scope — `owner_scope` in the body) | `POST /v1/integrations` |
| Edit an instance (rename, rotate credentials) | Per row: owner / `integration:manage` | `PATCH /v1/integrations/{id}` |
| Remove an instance | Per row: owner / `integration:manage` | `DELETE /v1/integrations/{id}` |
| Test a connection | Per row: owner / `integration:manage` | `POST /v1/integrations/{id}/test` |
| List containers (channels / repos / categories / projects) | Owner; any member for collective instances (they back the binding pickers) | `GET /v1/integrations/{id}/containers` |
| Create / delete a binding | Any member (lender rule, ADR-0086/0091) | `POST /v1/{forums,discussions,tickets}/:id/bindings` |
| Receive inbound webhook | Signature-verified (no JWT) | `POST /v1/inbound/{adapter}/events?collective_id=<slug>` |

---

## Walkthrough

Spines page, Credentials tab.

![Spines page, Credentials tab](images/integrations-spines-credentials.png)

Forum Spines tab with no binding yet.

![Forum Spines tab with no binding yet](images/integrations-forum-integrations.png)

Boot the stack (`make dev`) and grab tokens:

```bash
source tests/e2e/lib.sh
KAI_TOKEN=$(acquire_token kai dev)    # collective admin
SAM_TOKEN=$(acquire_token sam dev)    # regular partner
GATEWAY=http://localhost:7100
```

---

A `site_url`, `api_base` or `endpoint_url` must name a public address, unless the installation lists
its host in [`OUTBOUND_ALLOWED_HOSTS`](../runbooks/lifecycle/secrets-setup.md).

### Part A — Collective-owned instance (admin, shared)

Use this for a shared Slack notification channel or a collective-owned GitHub org. Partners do not need their own credentials.

#### A1. Register the instance

```bash
curl -sS -X POST "$GATEWAY/v1/integrations" \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -d '{
    "owner_scope": "collective",
    "adapter_type": "slack",
    "display_name": "Collective shared Slack",
    "credentials": {"bot_token": "xoxb-…", "signing_secret": "…"}
  }'
# → 201 {"status":"ok","id":"ci-uuid-…","adapter_type":"slack"}
COLLECTIVE_INTEGRATION_ID=ci-uuid-…
```

The gateway runs `auth.test` on Slack saves to capture the workspace URL for deep-links. Tokens are never echoed back. A non-admin posting `owner_scope: "collective"` gets a 403.

#### A2. Test the connection

```bash
curl -sS -X POST "$GATEWAY/v1/integrations/$COLLECTIVE_INTEGRATION_ID/test" \
  -H "Authorization: Bearer $KAI_TOKEN"
# → {"status":"ok","container_count":27}
# or {"status":"error","detail":"invalid_auth"}   (a readable verdict, not a 5xx)
```

#### A3. Wire up inbound events

Paste the following URL into your Slack app's *Event Subscriptions* or GitHub repo *Webhooks*:

```
http://localhost:7100/v1/inbound/slack/events?collective_id=c0
http://localhost:7100/v1/inbound/github-issues/events?collective_id=c0
```

In production replace the host with `$GATEWAY_PUBLIC_URL`.

---

### Part B — Partner-owned instance (any Partner, their own system)

Use this when each partner brings their own Slack workspace, GitHub org, or JIRA site. Credentials are encrypted with the partner's workspace key (ADR-0062) and are never visible to other partners.

#### B1. Register your integration

```bash
# Sam registers her firm's Slack workspace (no owner_scope ⇒ partner-owned)
curl -sS -X POST "$GATEWAY/v1/integrations" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -d '{
    "adapter_type": "slack",
    "display_name": "Sam'\''s firm Slack",
    "workspace_id": "'$SAM_WORKSPACE_ID'",
    "credentials": {
      "bot_token": "xoxb-…",
      "signing_secret": "…"
    },
    "meta": {
      "workspace_name": "Sam Engineering",
      "site_url": "https://sam-eng.slack.com"
    }
  }'
# → 201 {"status":"ok","id":"pi-uuid-…","adapter_type":"slack"}
PARTNER_INTEGRATION_ID=pi-uuid-…
```

```bash
# Sam registers her GitHub org
curl -sS -X POST "$GATEWAY/v1/integrations" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -d '{
    "adapter_type": "github-issues",
    "display_name": "Sam'\''s GitHub org",
    "workspace_id": "'$SAM_WORKSPACE_ID'",
    "credentials": {"token": "ghp_…", "org": "sam-engineering"}
  }'
```

```bash
# Marcus registers his JIRA site (OAuth 2.0 — store the refresh token)
curl -sS -X POST "$GATEWAY/v1/integrations" \
  -H "Authorization: Bearer $MARCUS_TOKEN" \
  -d '{
    "adapter_type": "jira",
    "display_name": "Marcus JIRA",
    "workspace_id": "'$MARCUS_WORKSPACE_ID'",
    "credentials": {
      "refresh_token": "…",
      "client_id": "…",
      "client_secret": "…",
      "site_url": "https://marcus-prop.atlassian.net"
    }
  }'
# To use an API token instead, send "token" and "account_email" (the Atlassian
# account that made the token) in place of the three OAuth fields.
```

#### B2. List your integrations

```bash
curl -sS "$GATEWAY/v1/integrations" \
  -H "Authorization: Bearer $SAM_TOKEN"
# → {"integrations":[{"id":"pi-uuid","owner_scope":"partner","adapter_type":"slack",
#     "display_name":"Sam's firm Slack","config":{...},
#     "creds_present":["bot_token","signing_secret"],"created_at":"…","inbound_ready":true}]}
```

One list serves every scope: rows carry `owner_scope`. Sam sees her own rows; collective rows appear only when the caller holds `integration:manage` (omitted otherwise — not an error). Secret values are never returned; `config` carries only the whitelisted non-secret fields (`org`, `api_base`, `site_url`, `account_email`, `endpoint_url`, `bucket`, `region`, `prefix`) so edit forms can prefill, and `creds_present` names the credential keys that hold a value (presence only) so the edit form can show *saved · leave blank to keep it* against write-only secrets instead of an empty field that reads as unconfigured.

#### B3. Edit an integration (rename, rotate a token)

A JIRA instance's site address is `site_url`. `api_base` is accepted as another name for it: a create or an edit that sends it, and a credential already stored under it, are read as `site_url`, and the next edit saves it under that name. Where both are present, `site_url` wins.

A JIRA instance that signs in with an API token holds two more fields: `token`, the API token, and `account_email`, the email of the Atlassian account that made it. With both, the gateway calls Jira with [Basic authentication](https://developer.atlassian.com/cloud/jira/platform/basic-auth-for-rest-apis/). Create the token with **Create API token**, not **Create API token with scopes**: a token with scopes is [taken at a different address](https://support.atlassian.com/atlassian-account/docs/manage-api-tokens-for-your-atlassian-account/), which the gateway does not call. A `token` with no `account_email` is sent as a Bearer token, as before; if Jira refuses it, the error says to add the email. An OAuth access token (from `refresh_token`) is always sent as Bearer.

One stored value does not survive every edit: an edit that moves a GitHub or JIRA instance to another server (`api_base`, `site_url`) clears its `webhook_secret` unless it sends a different one. Until a new one is set, the instance refuses every delivery.

```bash
curl -sS -X PATCH "$GATEWAY/v1/integrations/$PARTNER_INTEGRATION_ID" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -d '{
    "display_name": "Sam'\''s firm Slack (rotated)",
    "credentials": {"bot_token": "xoxb-NEW", "signing_secret": ""}
  }'
# → {"status":"ok","id":"pi-uuid-…","adapter_type":"slack"}
```

Credential merge semantics (ADR-0097): **non-empty fields overwrite, blank or absent fields keep the stored value** — secrets are write-only, so the form can't round-trip them; blank means "unchanged". Here the bot token rotates and the signing secret survives. `adapter_type` is immutable (a different system is a different instance), and the id never changes, so existing bindings survive the edit by construction. In the web UI, each row on Workspace settings → Integrations (and the admin console — same surface, ADR-0092) carries an **Edit** disclosure with exactly this form.

A saved secret stays with the address it was saved for. To change an address, enter its secret again in the same edit:

| Address | Enter again |
|---|---|
| `api_base` | `bot_token` or `token` |
| `site_url` | `token` or `refresh_token` |
| `endpoint_url` | `access_key` and `secret_key` |
| `smtp_host` | `smtp_password` |
| `imap_host` | `imap_password` |
| `caldav_url` | `app_password` |

Only secrets the integration already holds are asked for. Without them the edit is refused and nothing is saved:

```bash
curl -sS -X PATCH "$GATEWAY/v1/integrations/$PARTNER_INTEGRATION_ID" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -d '{"credentials": {"api_base": "https://slack.example.com/api"}}'
# → 400 {"status":"denied","reason":"changing api_base needs bot_token entered again"}
```

#### B4. Remove an integration

```bash
curl -sS -X DELETE "$GATEWAY/v1/integrations/$PARTNER_INTEGRATION_ID" \
  -H "Authorization: Bearer $SAM_TOKEN"
# → {"status":"ok"}
```

Per-row authz throughout: someone else's instance — for PATCH, DELETE, test, and containers alike — is a silent 404, indistinguishable from a missing row.

---

### Part C — Bindings

A binding wires a spine record (forum, discussion, or ticket) to a specific container in an external system, riding a specific instance's credentials (`partner_integration_id` carries the instance id).

Every binding names its integration, and the integration's kind matches the adapter. Inbound deliveries reach only the bindings of the integration that delivered them. A forum binding's reference, or one naming a single thread or issue, is bound once per adapter and scope type within a collective; several tickets or discussions can wait on the same repository, project, channel or address.

#### C1. Browse available containers

```bash
# List Slack channels behind one instance (yours, or a collective one)
curl -sS "$GATEWAY/v1/integrations/$PARTNER_INTEGRATION_ID/containers" \
  -H "Authorization: Bearer $SAM_TOKEN"
# → {"containers":[{"ref":"C12345ABCD","name":"general","visibility":"public"},…]}

# GitHub Discussions is two-stage: no "/" in the filter lists the owner's
# repos (from the instance's stored org + token, archived dropped); a full
# "owner/repo" filter lists that repository's discussion categories. The web
# binding picker drives this automatically — pick a repo, categories pop.
curl -sS "$GATEWAY/v1/integrations/$GHD_INTEGRATION_ID/containers?name_filter=sam-engineering/platform" \
  -H "Authorization: Bearer $SAM_TOKEN"
# → {"containers":[{"ref":"sam-engineering/platform#DIC_kwABC","name":"General"},…]}
```

Collective-owned instances are browsable by any member — they back the binding pickers (names only, never credentials).

#### C2. Bind a forum to Slack (using Sam's instance)

```bash
FORUM_ID=<forum-uuid>
curl -sS -X POST "$GATEWAY/v1/forums/$FORUM_ID/bindings" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -d '{
    "adapter_type": "slack",
    "external_ref": "C12345ABCD",
    "is_primary": true,
    "partner_integration_id": "'$PARTNER_INTEGRATION_ID'",
    "container_id": "C12345ABCD"
  }'
# → {"status":"ok","id":"binding-uuid"}
```

Posting a message to the forum now mirrors it to Sam's Slack channel using **Sam's bot token** — not a shared collective credential.

#### C3. Bind a forum to a GitHub Discussions category

```bash
curl -sS -X POST "$GATEWAY/v1/forums/$FORUM_ID/bindings" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -d '{
    "adapter_type": "github-discussions",
    "external_ref": "sam-engineering/platform/0",
    "is_primary": false,
    "partner_integration_id": "'$GHD_INTEGRATION_ID'",
    "container_id": "sam-engineering/platform#DIC_kwABC"
  }'
```

`external_ref` uses `{owner}/{repo}/{discussionNumber}` format. When a discussion is first opened via `OpenThread`, the platform creates a new Discussion in the specified category and records the number. After that, `PostMessage` appends a DiscussionComment.

#### C4. Bind a ticket to a JIRA project

```bash
TICKET_ID=<ticket-uuid>
curl -sS -X POST "$GATEWAY/v1/tickets/$TICKET_ID/bindings" \
  -H "Authorization: Bearer $MARCUS_TOKEN" \
  -d '{
    "adapter_type": "jira",
    "external_ref": "PROP-42",
    "is_primary": true,
    "partner_integration_id": "'$JIRA_INTEGRATION_ID'",
    "container_id": "PROP"
  }'
```

`external_ref` is the JIRA issue key (`PROJECT-N`). Adding a comment to the ticket mirrors it to JIRA using Marcus's OAuth token. The gateway handles token refresh transparently — if the access token has expired, it exchanges the stored refresh token before the API call.

---

### Part D — Inbound events (webhooks)

Configure the external system to send events back to the Collective:

```
# Slack Event Subscriptions URL:
http://localhost:7100/v1/inbound/slack/events?collective_id=c0

# GitHub Discussions webhook (on the repo):
http://localhost:7100/v1/inbound/github-discussions/events?collective_id=c0
Events: discussion, discussion_comment

# JIRA webhook (on the site):
http://localhost:7100/v1/inbound/jira/events?collective_id=c0
Events: jira:issue_created, jira:issue_updated, jira:issue_deleted,
        comment_created, comment_updated, comment_deleted
```

The gateway tries the inbound secret of every registered instance in the collective, and a delivery acts as the instance that verified it (ADR-0093); when a personal and a collective-owned instance both verify, the collective-owned one is used. When several personal instances verify and no collective-owned one does (they share a secret), each receives the delivery and reaches its own bindings. A delivery no secret verifies is refused with 401, including JIRA when no secret is set. The list projection's `inbound_ready` flag tells you whether an instance carries its inbound secret yet.

| Verified by | Bindings it reaches | Handles it maps to members |
|---|---|---|
| Collective-owned instance | Any binding of its adapter in the collective | Any handle proven on it |
| Personal instance | Only bindings recorded against that instance | Only its owner's own, proven on it |

**A handle is proven before it counts** (ADR-0135). A member links their id under **My profile** → **Integration identities** and proves it: for Slack, a one-time code the integration sends to them; for GitHub or JIRA, a line they post as a new comment, which the webhook delivers, so the instance needs a webhook secret. A proof counts only on the instance it was made through. Until then their messages show the outside name, and mirrored posts carry their Collective name. Whoever holds an instance's secrets could read a code or forge a comment, and so prove a handle on it.

Changing an instance's address (`api_base`, `site_url`), or giving a Slack instance a token not confirmed as the same team, ends the proofs made on it, and each member proves their handle again. Moving a GitHub or JIRA instance also clears its webhook secret unless the same edit sends a different one: set a new secret here and on the new server to receive its events again.

A binding with no instance recorded is reached only by a collective-owned one. A verified delivery with no binding it may reach is answered 200 and changes nothing.

> **Upgrading:** a JIRA integration with no webhook secret stops receiving events until one is set. The other changes are in the ADR-0093 amendment's upgrade note.

The Collective echo-suppresses its own outbound posts so they don't loop back as spine stubs.

---

## Testing locally with `api_base` overrides

For Slack and GitHub, `api_base` redirects all API calls to a mock server — useful for local testing without real credentials:

```bash
# Start a mock that logs requests and returns canned responses
# (e.g. a simple httptest.Server in a test helper, or json-server)
MOCK_URL=http://localhost:9999

curl -sS -X POST "$GATEWAY/v1/integrations" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -d '{
    "adapter_type": "slack",
    "display_name": "Mock Slack",
    "workspace_id": "'$SAM_WORKSPACE_ID'",
    "credentials": {"bot_token": "xoxb-mock", "api_base": "'$MOCK_URL'"}
  }'
```

For JIRA, set `site_url` to point at your mock server. For GitHub Discussions, set `api_base`.

---

## The executable twins

Instance CRUD over the real crypto path — including PATCH merge semantics (blank keeps the stored secret), per-row 404s, and personal-secret inbound verification — is exercised by `tests/e2e/33-discussion-forums.sh` (sections 33K/33L). The s3 instance + store flow lives in `tests/e2e/47-store-spine.sh`. A full outbound-mirror twin (mock-Slack asserting `chat.postMessage` calls) remains blocked on the mock-adapter infrastructure that backs Tutorial 29 — tracked separately. What a verified delivery may reach and map is exercised by `tests/e2e/75-inbound-webhook-trust.sh`.
