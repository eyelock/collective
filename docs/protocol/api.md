<!-- audience: user -->
# HTTP API Reference

Narrative companion to the machine-readable spec. Covers auth models, silent denial, pagination conventions, and the *why* behind response shapes that are hard to encode in a spec. For MCP tools, see [`mcp-tools.md`](./mcp-tools.md).

## Authentication

The platform uses six auth mechanisms. Most `/v1/*` endpoints require the first:

1. **Partner JWT** — `Authorization: Bearer <jwt>` issued by Keycloak (`POST /realms/c0/protocol/openid-connect/token`). The platform extracts `partner_id` from the custom claim (falling back to `sub`) and `collective_id` (the collective slug). Issuer + audience must match `OIDC_ISSUER_URL` / `OIDC_AUDIENCE`. The concierge, gateway, registry, **and meter** each validate independently (ADR-0031) — defence in depth; there is no "trusted internal service" any more.
2. **Member session tokens** — collective-signed JWTs the gateway mints on invite acceptance (`token_type: member_session`, 12-hour TTL, ADR-0069/0077). Accepted everywhere partner JWTs are: the gateway publishes its JWKS at `/v1/.well-known/jwks.json` and the registry/meter trust that issuer alongside Keycloak.
3. **Call-tokens** — short-lived collective-signed JWTs for service-to-service hops (ADR-0071): gateway → partner runtime, internal dispatch, and the registry's internal parties read (ADR-0084). Verified **in-handler** against the collective JWKS with an audience bound to the target endpoint; these routes bypass the partner-JWT middleware.
4. **HTTP Basic + PAT** — the registry's `/git/*` endpoints. The PAT (`cpt_…`, created via the workspace tokens API) goes in the Basic-auth password field; only its SHA-256 hash is stored.
5. **Evals access token** — a `cpt_…` token with scope `evals:run`, as a bearer token on the eval run routes only (see [Evals token](#evals-token-adr-0198)).
6. **Webhook signatures** — the gateway's `/v1/inbound/{adapter}/events` verifies the adapter's native scheme (Slack signing secret, GitHub `X-Hub-Signature-256`, Jira webhook secret).

### Silent denial (NFR10)

Where reads are party-scoped, a non-party gets the **same 404 as a non-existent resource** — existence is never leaked. This applies to questions, single interactions, conversations, reviews, consultancy engagements, tickets, store contexts, and the internal parties read. The transitions endpoint goes one further and returns an empty list. Where a resource is *visible* but the caller may not *write* it, the response is **403** with a human-readable reason (tickets are the canonical case — ADR-0087).

### Pagination convention (ADR-0139)

List endpoints return their rows as a **bare array** and advertise the next page in an
[RFC 8288](https://www.rfc-editor.org/rfc/rfc8288) `Link` header:

```
Link: </v1/interactions?…&limit=50&after=eyJ0Ijoy…>; rel="next"
```

The **presence of `rel="next"` is the only "has more" signal** — its absence means last page.
There is no `has_more` body field. The `next` URL is opaque (offset or keyset is the endpoint's
internal choice). Query contract:

- **Page** — `?limit=N` (default 50, max 100) + opaque `?after=<cursor>`.
- **Sort** — `?sort=-field` (JSON:API syntax; allowlisted fields, always an `id` tiebreaker).
- **Filter** — named allowlisted params per endpoint; `collective_id` is always server-enforced.

A cursor is valid only for the `(sort, filter)` it was issued under. Clients page via the `Link`
header; internal/background consumers that need every row follow `rel="next"` to exhaustion (the
`libs/svcclient` `ListAll` helper).

> **Migration in progress.** Endpoints below still showing a `{ …, limit, offset, has_more }`
> body shape predate ADR-0139 and are being moved onto the `Link`-header standard; the body field
> form is deprecated, not the target.

## Gateway (`:7100`)

The MCP permission gateway. Single enforcement point. Fast and lean per PRD NFR1 (<200ms p95).

### Public + infrastructure

| Route | Auth | Purpose |
|---|---|---|
| `GET /health` | none | Liveness. `{ "service": "gateway", "status": "ok" }` |
| `GET /v1/.well-known/jwks.json` | none | The collective's call-token + member-session public key set (ADR-0032/0071) |
| `POST /v1/internal/dispatch` | call-token (`collective:internal/dispatch` audience) | Internal reply dispatch for channel adapters. Body: `{ collective_id, caller_partner, kind: "question"\|"review"\|"discussion", subject_id, text }` → routes to the answer / review-turn / discussion-reply core. 200 `{status:"ok"}`; 400 invalid body; 401 bad token |
| `POST /v1/inbound/{adapter}/events?collective_id=` | adapter webhook signature | Inbound webhooks for `slack`, `github-issues`, `github-discussions`, `jira`. GitHub deliveries deduped on `X-GitHub-Delivery` (duplicates → 200 silently). 400 unknown adapter / missing collective_id; 401 bad signature; 404 unknown collective or adapter not configured |
| `POST /v1/invitations/accept` | invite token (anonymous) | Body `{ token, username, display_name }`. Validates via registry, mints the member session: 200 `{ status, token, partner_id, username, collective, tier, token_type: "member_session" }`. 404 invalid/expired token (silent); 409 token already used / username taken; 502 registry unreachable |

### `POST /v1/interactions`

The platform's main submission endpoint. Engagement level decides what happens downstream — see the `engagement_level` switch in `services/gateway/main.go::handleInteract`.

**Request:**
```json
{
  "agent_id": "<uuid>",
  "engagement_level": "probe" | "assistant" | "question" | "review" | "consultancy" | "discussion",
  "payload": { … }
}
```

`engagement_level` defaults to `assistant` if omitted. `question`, `review`, and `consultancy` route to their engagement flows; `probe` returns a can-handle signal without invoking the agent; `assistant` (and `discussion`, the forum agent-reply level) execute the agent.

A `bounded` grant allows `probe` only; any other level answers **403**. An agent that requires approval answers **202** `pending_approval` and runs once its owner approves, on its configured runtime. While that owner is deactivated it answers **200** `not_taking_requests` and queues nothing. Concierge confirmations and forum mentions follow the same access, approval and runtime rules, and a confirmation checks access again when it is confirmed.

If the caller leaves while an agent is running, the run stops and is still recorded as an `interaction.executed` with `status` `cancelled`. Its `response_payload` holds `error` and, when a tool loop had finished model calls, their `model`, `tokens` and `calls`. Each finished call is metered as `llm.usage`. The call under way is not metered, and a partner-hosted runtime reports no usage for a run it did not answer. A Concierge confirmation is recorded the same way, and so is an approved interaction whose owner leaves during the run and a forum agent run whose poster leaves ([ADR-0196](../architecture/adr/0196-an-approval-or-mention-cut-short-is-recorded.md)). A forum reply that had already finished is saved and metered. A forum agent run that fails, runs out of time or answers with no text posts no reply; it is recorded at `discussion` level with the run's status, and its finished model calls are metered.

An agent the collective owns has no owner to take a question or a review. `question`, and opening a `review`, answer **409** with `{ "status": "denied", "reason": "the collective runs this agent, so it takes no questions or reviews; you can still ask the agent" }`. Asking it (`probe`, `assistant`) works as for any agent, and a turn on a review already open is still accepted.

**Response (assistant — 200):**
```json
{
  "status": "ok",
  "interaction_id": "<uuid>",
  "engagement_level": "assistant",
  "agent_name": "tell-me-a-joke",
  "owner_partner": "<uuid>",
  "result": { "joke": "…" },
  "safeguards": {
    "ai_declaration":      "…",
    "guidance_disclaimer": "…",
    "source_attribution":  { "agent": "<name>", "owner_partner": "<uuid>", "owner_username": "<username>" },
    "escalation_path":     { "method": "consultancy", "agent_id": "<uuid>", "description": "…" }
  }
}
```

For an agent the collective owns, `source_attribution.owner_partner` and `owner_username` are empty, `source_attribution.owner_scope` is `"collective"` (the field is omitted otherwise) and `escalation_path.method` is `"none"`.

The `safeguards` block is **only** populated when `engagement_level=assistant` and `status=ok`. It is platform-attached at the gateway — no agent can disable or override it (PRD FR35/36/37, "Safety is a Gateway Behaviour").

**Level-specific response fields** (peers of `result`):
- **probe** — result body is `{ can_handle, confidence, reason }`.
- **question** — result body is `{ question_id, message }` plus top-level `question_id`. Missing `payload.question` → 400.
- **review** — result body is `{ thread_id, turn_id, message }` plus top-level `thread_id` + `turn_id`. Payload: `{ thread_id? , topic (required when opening, ≤200 chars), text, source_kind?: "ask", source_id? }`. Opening with a `source_kind`/`source_id` pair links the review to an ask and pins the target to the ask's owner (ADR-0074); either ask party (asker or owner step-in) may open. Posting a turn requires thread participation — ACLs are not re-checked once the thread is open. 409 if the source rung is superseded.
- **consultancy** — propose: payload `{ client_partner, topic (≤200), scope, compensation_amount?, compensation_currency? (default USD), compensation_note?, sla_response_window?, sla_note?, intent_id?, source_kind?: "review", source_id? }`; only the agent owner may propose; result carries `engagement_id` (also top-level). Turn: payload `{ engagement_id, text }`; participants only (403), engagement must be `accepted` (409).
- **`requires_approval` agents** — the interaction parks instead of executing: **202** with `status: "pending_approval"` and `result: { pending_id, message }` (FR31, ADR-0054). No safeguards (nothing ran yet). While the owner who would approve is deactivated, nothing parks: **200** with `{ "status": "not_taking_requests", "reason": "this agent is not taking requests at the moment", "engagement_level": "…", "agent_name": "…" }`. A forum mention gets that reason as a reply in the thread.
- **Partner-runtime agents** (`runtime_url` set) — the gateway mints a call-token and POSTs to the runtime; the result merges the runtime's fields with platform fields (`model`, `tokens`, `cost_usd`, `duration_ms`, `runtime_safeguards`). Runtime failure maps to `status` ∈ `error | timeout | rate_limited | denied:partner_auth | denied:partner_payment`.

**Response (denied — 403):** `{ "status": "denied", "reason": "open deny", "agent_name": "…" }`

**Other errors:** 400 invalid JSON / `agent_id` / `engagement_level`, or missing level-required payload fields; 401 missing/invalid Bearer; 404 agent not found; 500 outbox write failed; 502 registry unreachable.

### `GET /v1/agents/{id}/safeguards`

Preview the exact safeguards block the gateway would attach for this agent. 404 if the agent doesn't exist **or** the caller lacks access (silent denial). No outbox event.

### Agent evals (ADR-0177)

Only a member who can edit the agent may use these routes: its owner, a member with `agent:edit` on its workspace, or with `agent:manage_collective` for a collective-owned agent. Anyone else gets **403**, including a member who can ask the agent.

| Route | Behaviour |
|---|---|
| `GET /v1/agents/{id}/evals` | `{ evals, revision, example?, max_cases, access }`. `access` says whether other members can ask the agent today: `everyone`, `named_members` or `nobody`. `evals` is `null` and `revision` `0` when nothing is saved; `example` is then the suite shipped under the agent's name, if there is one |
| `PUT /v1/agents/{id}/evals` | Body `{ evals, revision }`, `revision` being the one the edit started from → **200** `{ status, revision, case_count }`. **409** if the suite was saved since; **400** for an invalid suite or more than 20 cases |
| `GET /v1/agents/{id}/evals/estimate` | The cost of a run of the saved suite, without starting it. Query `target_vendor`, `target_model` (the judge's model) → `{ amount_usd, price_status, answers, grading, payer, basis, cases, estimate_code }`; see below. **400** if no suite is saved; **409** with the reason if there is no usable key |
| `POST /v1/agents/{id}/evals/runs` | Runs the saved suite. Body `{ estimate_code, max_cost_usd?, target_vendor?, target_model? }` (the judge's model) → **202** `{ run_id, status: "queued", suite_revision }`. **400** if none is saved. **409** with the reason if there is no usable key. **428** with no `estimate_code`; **409** `{ error, estimate }` if the suite, a model, the payer or the key that pays has changed since the estimate, or if the estimate does not pass `max_cost_usd` (see [Maximum cost](#maximum-cost-of-a-run)). Nothing runs on any of these |
| `GET /v1/agents/{id}/evals/runs` | Runs, newest first: `{ run_id, status, reason?, created_at, benchmark, vendor, model, skill_versions, payer?, cost, answer_model?, mark?, grader_warning? }` |
| `GET /v1/agents/{id}/evals/runs/{run_id}` | One run: the same fields without `grader_warning`, plus `cases` once it has finished: `{ case_id, prompt, output, results, passes, total, skipped, reachability_error?, reason? }`, `reason` on each failed case. `passes` and `total` count assertions and checks, not cases |

The estimate has two parts, `answers` and `grading`, each `{ model: { vendor, model }, key_source, amount_usd, price_status }`. `grading` is `null` when no case has assertions. `price_status` is `estimated`, `no_price_set` or `not_known` (answers from a Partner's own runtime, which have no `model`). The top-level `amount_usd` is the two parts together, and is `null` unless each part has an amount: a missing price is never `0`. `basis` is `last_run` when the agent's last run whose calls all answered used the same models, and its tokens per case are used; otherwise `length`, from the length of the prompt, skills and cases and the full answer allowance. The estimate is not a limit: an agent with tools can call its model more than once a case.

`cost` is what a run actually cost, `{ status, actual_usd, grading_usd? }`. `status` is `final`, `pending` (not finished, or the ledger does not yet hold every call), `no_price_set`, `not_known` (the run's answers came from a Partner's own runtime, even when none arrived; `grading_usd` is what grading cost, when it was graded) or `not_recorded` (a run from before costs were recorded, or one that ended before it reached a case). `actual_usd` is `null` unless `status` is `final`.

A run asks the agent as the member who submitted it: the right to edit admits them, the owner's approval step is skipped, and the interaction is marked as a test that never counts as live use. No request field or header can set that mark. A run ends in `error`, with `reason` saying why and nothing sent to the agent, if that member can no longer edit the agent or has been deactivated when it starts. A run is started at most 3 times, and no answer is asked for twice. `evals` is an `evals.json` document (ADR-0140 §1).

`vendor` and `model` name the judge's model, not the agent's; `answer_model` `{ vendor, model }` is the model asked to answer, absent on a Partner's own runtime and on an earlier run. `skill_versions` lists the skill versions the run tested, `[{ skill_id, name, version_id, seq, content_hash? }]`, fixed when the run starts. It is `null` when no versions were recorded (an earlier run, one that has not started, or an agent on its Partner's own runtime) and `[]` when the run had no skills.

A finished run carries `mark`, `{ state, changed?, skills?, note? }`, worked out when it is read. `state` is `current`, `out_of_date` or `not_known` (an earlier run, `note`: `not known what was tested`). `changed` names each part that differs from what the run tested, `prompt`, `skills`, `model` or `cases`, and `skills` names the skills. Changing a part back removes it. For an agent on its Partner's own runtime, `note` says that changes on that runtime are not known. A different grading model does not change the mark; in the list, `grader_warning` is set on a run graded by another model than the graded run before it. `mark` is absent while a run is going, or if the agent can't be read.

A run also ends in `error` if the agent's prompt or model changes between two of its answers, a move to or from its Partner's own runtime included.

### Approval gate (FR31, ADR-0054)

| Route | Behaviour |
|---|---|
| `GET /v1/interactions?status=pending_approval` | `{ caller, pending: [{ id, collective_id, agent_id, agent_name, caller_partner, owner_partner, engagement_level, request_payload, status, created_at }] }`. Only interactions whose agent the caller **owns**; non-owners just see an empty list |
| `POST /v1/interactions/{id}/approve` | Owner-only. Re-invokes the agent synchronously and returns the real `InteractResponse` (with safeguards where applicable). 404 not found / not owner (silent); 409 no longer pending. The interaction is `approved` before the run starts, so a second approval or a stop during the run answers 409 and does not run or end anything ([ADR-0197](../architecture/adr/0197-an-approval-is-claimed-before-its-run.md)). A run lost to a gateway restart is recorded as `cancelled` about five minutes after the approval, unmetered. The approval is used up once the run starts: if the owner leaves during it, the interaction is `approved`, its record is `cancelled` and the caller is notified |
| `POST /v1/interactions/{id}/stop` | Owner-only, terminal. 200 `{ status: "stopped", result: { pending_id, message } }`. 404 / 409 as above |

### Questions

#### `POST /v1/questions/{id}/answers`

Reply to a question. Only the question's `target_partner` is permitted.

**Request:** `{ "answer": "the reply text" }` → **200** `{ "status": "ok", "question_id": "<uuid>" }`

**Errors:** 400 invalid body/UUID/empty answer; 401 auth; **403** caller is not the target; 404 question not found; 409 question no longer open.

#### `GET /v1/inbox[?include=all]`

Everything awaiting the caller's attention — no longer just questions:

```json
{
  "caller": "<uuid>",
  "questions":   [ { "id", "asker_partner", "asker_username", "target_partner", "target_username", "agent_id", "agent_name", "question", "answer?", "status", "asked_at", "answered_at?" } ],
  "reviews":     [ <review thread summaries — see reviews below> ],
  "consultancy": [ <engagement summaries — see consultancy below> ]
}
```

Open items asked of the caller by default; `?include=all` adds the open items the caller opened (questions, reviews and consultancy proposals).

#### `GET /v1/questions/{id}`

One question. Visible to the asker and the target only; everyone else gets **404** (silent denial — NFR10). Includes `answer` + `answered_at` once answered.

### Asks, conversations + recognition (ADR-0074/0078)

| Route | Behaviour |
|---|---|
| `GET /v1/me/interactions` | `[…]` (bare array, ADR-0139) — recent agent-handled asks (`assistant` level) where the caller is owner **or** asker. Rows: `{ asker_partner, asker_username, owner_partner, owner_username, agent_id, agent_name, question, answer?, conversation_id, status, asked_at, answered_at? }` |
| `GET /v1/interactions/{id}` | One ask. Owner or asker only; others **404** (silent) |
| `GET /v1/conversations/{id}` | `{ conversation_id, title, turns: […] }` — the stitched multi-turn ask thread (ADR-0078). Party-guarded; non-parties **404** |
| `GET /v1/collab/{kind}/{id}/transitions` | The deepening log for a rung. `{kind}` ∈ `ask \| review \| consultancy`; `{id}` is the rung's public id (ask outbox_id / thread_id / engagement_id). `{ transitions: [{ from_kind, from_id, to_kind, to_id, dial, from_value, to_value, actor_kind, actor_id, reason, recorded_at }] }`. Non-parties get an **empty list** (deny-as-absent) |
| `GET /v1/me/recognition` | `{ onboarding_level, answered_questions, reviews_participated, reviews_resolved }` — read-side derivation, no new tracking (FR52) |

### Notifications

| Route | Behaviour |
|---|---|
| `GET /v1/notifications[?include_seen=true&limit=&offset=]` | **Bare array** (ADR-0139) `[{ id, recipient_partner, notification_type, subject_id?, preview?, created_at, seen_at? }]`; next page via the `Link: …; rel="next"` header. Unseen by default. The full `notification_type` vocabulary lives in [`events.md`](./events.md#notifier) |
| `POST /v1/notifications/{id}/seen` | 200 `{ status, id }`. **404** if missing, not the recipient, or already seen — three cases, one response, by design |
| `PUT /v1/notifications/seen` | 200 `{ status, marked_seen: <int> }`. Idempotent |
| `POST /v1/notifications/subject/{subject_id}/seen` | Batch mark by subject (e.g. a thread id; ≤200 chars). 200 `{ status, marked: <int> }`. Idempotent |

### Reviews

Threads are **opened and turned via `POST /v1/interactions` with `engagement_level=review`** (above); these routes manage and read them.

| Route | Behaviour |
|---|---|
| `GET /v1/reviews[?status=open\|resolved\|expired]` | `[{ thread_id, asker_partner, asker_username, target_partner, target_username, agent_id, agent_name, topic, status, opened_at, last_activity_at, resolved_at?, turn_count, source_kind?, source_id?, last_turn_author? }]` — bare array (ADR-0139), caller's threads only, paginated via `?limit=`/`?offset=` + `Link: rel="next"` |
| `GET /v1/reviews/{id}` | Thread summary + `turns: [{ turn_id, author_partner, author_username, body, posted_at }]`. Non-participants **404** (silent) |
| `POST /v1/reviews/{id}/resolve` | Either participant. 200 `{ status, thread_id }`; 404 silent; 409 already resolved |

### Consultancy

Proposals and turns go via `POST /v1/interactions` with `engagement_level=consultancy` (above); these routes manage and read them.

| Route | Behaviour |
|---|---|
| `POST /v1/consultancies` | Capture intent before a formal proposal. Body `{ use_case, agent_id?, expected_value? }` → 200 `{ status, intent_id }` |
| `POST /v1/consultancies/{id}/accept` | **Client only** (403 otherwise). The free→paid boundary (ADR-0074 slice 3). 200 `{ status, engagement_id, new_status: "accepted" }`; 404 silent; 409 not `proposed` |
| `POST /v1/consultancies/{id}/decline` | Client only. Same shape, `new_status: "declined"` |
| `POST /v1/consultancies/{id}/resolve` | Either party. `new_status: "resolved"`; 409 unless `accepted` |
| `GET /v1/consultancies[?status=]` | `[{ engagement_id, provider_partner, provider_username, client_partner, client_username, agent_id, agent_name, topic, scope, compensation_amount, compensation_currency, compensation_note?, sla_response_window?, sla_note?, status, proposed_at, last_activity_at, responded_at?, resolved_at?, turn_count, source_kind?, source_id? }]` — bare array (ADR-0139), caller's engagements only, paginated via `?limit=`/`?offset=` + `Link: rel="next"` |
| `GET /v1/consultancies/{id}` | Summary + `turns: […]` + `breaches: [{ owing_partner, owing_username, waiting_partner, waiting_username, due_at, detected_at }]`. Non-participants **404** (silent) |

### Forums + discussions (ADR-0051)

| Route | Behaviour |
|---|---|
| `GET /v1/forums` | `{ forums: [{ forum_id, scope_type, scope_id, slug, name, description, is_private, slack_channel_id?, discussion_count, created_by }] }` |
| `GET /v1/forums/{id}` | Forum + its `discussions: […]` + display hints `can_manage` / `owns` (enforcement lives on the mutating endpoints) |
| `POST /v1/forums/{id}/discussions` | Body `{ topic (≤200), text }` → 200 `{ status, discussion_id, message_id }` |
| `GET /v1/discussions/{id}` | Discussion + `messages: [{ message_id, author_partner?, author_username?, author_agent?, author_agent_name?, body, chain_depth, posted_at, safeguards? }]` — agents are first-class authors, and each agent message carries `safeguards` (the same block as an assistant answer); agent chain depth capped at 2 |
| `POST /v1/discussions/{id}/messages` | Body `{ text }` → 200 `{ status, discussion_id, message_id }`. `@agent-name` mentions (and subscribed agents) trigger metered agent replies. 409 discussion not open |
| `GET /v1/me/discussions` | Discussions the caller participates in |
| `POST /v1/discussions/{id}/mute` / `…/unmute` | 200 `{ status, muted: true\|false }` |

Forum **creation and archival** are registry endpoints (RBAC lives there) — see [Registry · Forums admin](#forums-admin).

### Tickets (ADR-0072/0087)

The unified Task surface. Lifecycle is Model B: created as `draft`, promoted to `ticket` explicitly (or implicitly by binding).

**Authorization is anchor-driven (ADR-0087)** — each ticket has exactly one anchor that decides its gate:
- **Project-anchored** (`project_id` set): visibility needs `project:read` or `project:contribute`; writes need `project:contribute`. Moving a ticket *into* a project needs contribute at the **target** project.
- **Source-anchored** (`source_kind`/`source_id` set — `review | consultancy | discussion`): the caller must be a party to the source collaboration (resolved via the registry's internal parties read, ADR-0084).
- **Standalone**: author or assignee only (an agent assignee admits the agent's owner, ADR-0074).

On top of the anchor, the author and assignee always see their own tickets. The two contractual failure modes: **invisible → 404** (absent and invisible are indistinguishable — never leak existence), **visible but unwritable → 403** (with a human, anchor-specific reason).

| Route | Behaviour |
|---|---|
| `GET /v1/tickets[?project_id=\|none&status=&lifecycle=&assignee_partner=&assignee_agent=&source_kind=&source_id=]` | `{ tickets: [{ ticket_id, project_id?, project_slug?, project_name?, title, body, status, external_status?, lifecycle, assignee_partner?, assignee_agent?, source_kind?, source_id?, created_by, created_by_username, created_at, updated_at, comment_count }] }` — post-filtered to the caller's visible set |
| `POST /v1/tickets` | Body `{ title, body, project_id?, assignee_partner? ⊕ assignee_agent?, source_kind?+source_id? }` → 200 `{ status, ticket_id }`. New tickets are **drafts**. 403 anchor gate; 409 source rung superseded |
| `GET /v1/tickets/{id}` | Summary + `comments: [{ comment_id, author_partner?, author_username?, author_agent?, author_agent_name?, body, created_at }]`. Invisible → **404** |
| `PATCH /v1/tickets/{id}` | Optional fields: `title, body, status (todo\|in_progress\|blocked\|done), project_id ("" moves out), assignee_partner, assignee_agent ("" clears; XOR)`. Contract fields mirror to bound external trackers. Unwritable → **403** |
| `POST /v1/tickets/{id}/comments` | Body `{ text }` → `{ status, comment_id }`. Write gate |
| `POST /v1/tickets/{id}/promote` | `draft → ticket` (idempotent). Write gate. `{ status, lifecycle: "ticket" }` |
| `POST /v1/tickets/{id}/close` | Body `{ resolution }` → `{ status }`. Write gate (contribute covers close — not owner-only) |

### Integrations (ADR-0086/0097)

ONE resource for both owner scopes; **authorization derives from the loaded row's `owner_scope`, never the URL** — partner rows answer only to their owning partner (anyone else's request is a silent 404, indistinguishable from a missing row), collective rows to `integration:manage` (registry check, ADR-0091). Secrets are **write-only** (never returned; encrypted at rest under the row's own key). `config` carries ONLY the whitelisted non-secret fields (`org`, `api_base`, `site_url`, `account_email`, `endpoint_url`, `bucket`, `region`, `prefix`) so edit forms can prefill.

| Route | Auth | Behaviour |
|---|---|---|
| `GET /v1/integrations` | any member | `{ integrations: [{ id, owner_scope, adapter_type, display_name, meta?, config?, creds_present?, created_at, inbound_ready }] }` — the caller's own partner-owned rows always; collective-owned rows included only for holders of `integration:manage` (omitted, not an error). `creds_present` names the credential keys holding a value (presence only, never values) so edit forms can mark saved secrets |
| `POST /v1/integrations` | per body scope | Body `{ owner_scope? ("partner" default \| "collective"), adapter_type, display_name, workspace_id (partner scope), credentials: {…}, meta? }` → **201** `{ status, id, adapter_type }`. Partner scope stamps the caller as owner; collective scope needs `integration:manage`. Adapter types: `slack`, `github-issues`, `github-discussions`, `jira`, `email`, `github-repo`, `s3`. Jira with an API token takes `site_url`, `token` and `account_email` (the Atlassian account that made the token). Slack saves run `auth.test` to capture workspace identity (non-fatal) |
| `PATCH /v1/integrations/{id}` | per row | Body `{ display_name?, credentials? }`. Credential merge: non-empty fields overwrite, blank/absent fields keep the stored value (decrypt → overlay → re-encrypt, never a partial set). Changing an address (`api_base`, `site_url`, `endpoint_url`, `smtp_host`, `imap_host`, `caldav_url`) needs the stored secrets used with it in the same request, else 400 with the reason; sending the same address back is not a change. `adapter_type` is immutable; the id never changes, so bindings survive. Slack connection-field changes re-run `auth.test` |
| `DELETE /v1/integrations/{id}` | per row | `{ status }` |
| `POST /v1/integrations/{id}/test` | per row | Live connectivity probe. Non-email adapters: `ListContainers` → `{ status: "ok", container_count }`. Email adapter: SMTP connect + auth check → `{ status: "ok" }`. All adapters: `{ status: "error", detail }` on failure — credential rejection is a readable outcome, not a 5xx |
| `POST /v1/integrations/{id}/set-notification-sender` | `integration:manage` (collective-owned email only) | Designates this collective-owned email integration as the platform notification sender; clears the flag on any prior sender (exclusive). 200 `{ status: "ok" }`. The notifier fetches creds from the designated instance on startup and on each `NOTIFIER_CREDS_REFRESH_INTERVAL` tick (ADR-0102 §6) |
| `GET /v1/integrations/{id}/containers[?name_filter=&visibility=&cursor=&page_size=]` | owner, or any member for collective-owned instances | `{ containers: [{ adapter, ref, name, visibility?, topic? }], next_cursor? }` — Slack channels, GitHub repos, Jira projects. GitHub Discussions is two-stage: a filter without "/" lists the owner's repos (the instance's stored org + token — archived repos dropped); "owner/repo" lists that repository's categories. Read-level: collective instances back the binding pickers (names only, never creds) |

### Bindings

Bindings mirror a Collective resource to an external container. **The lender rule (ADR-0086):** a *partner-owned* integration may only be bound by its owner, and only where that owner controls the resource; *collective-owned* integrations need only the resource's write right.

| Route | Behaviour |
|---|---|
| `GET /v1/forums/{id}/bindings` | `{ bindings: [{ id, scope_type, scope_id, adapter_type, external_ref, is_primary, created_at, deep_link, partner_integration_id?, container_id?, container_provisioned, paused }] }` — any member may read. `paused` is true while the binding uses a personal integration whose owner is deactivated: nothing is sent or received through it |
| `POST /v1/forums/{id}/bindings` | Body `{ adapter_type, external_ref, is_primary?, partner_integration_id, container_id?, container_provisioned? }`. The integration's kind matches `adapter_type` (400 otherwise); a forum binding's `external_ref`, or one naming a single thread or issue, is bound once per adapter and scope type in a collective (409). Needs `channel:manage` at the forum or collective scope + lender rule. `is_primary` clears the flag on siblings |
| `GET /v1/discussions/{id}/bindings` | Discussion-level + inherited forum-level bindings |
| `POST /v1/discussions/{id}/bindings` | As forum bindings (permission resolves via the parent forum) |
| `DELETE /v1/bindings/discussion/{id}` | `channel:manage` over the binding's scope |
| `GET /v1/tickets/{id}/bindings` | Ticket-visibility gate (404 if invisible). Each binding carries `paused`, as on the forum list |
| `POST /v1/tickets/{id}/bindings` | Ticket **write** gate + lender rule. Binding a draft **auto-promotes** it to `ticket` |
| `DELETE /v1/bindings/ticket/{id}` | Unbinding is a write to the bound ticket |

### Demand + suggestions

#### `POST /v1/demand/signals`

Record an unmatched-demand signal (FR24/FR25, ADR-0034). Called by the Concierge when discovery or probing finds no agent — the Concierge holds no Postgres connection, so the gateway owns the write. Emits `demand.unmatched`. `caller_partner` + `collective_id` come from the verified JWT, never the body.

**Request:** `{ "query_text": "…", "signal_type": "probe-all-declined" | "discover-empty", "candidate_count": 3 }` → **200** `{ "status": "ok", "signal_id": "<uuid>" }`. Empty `query_text` or unknown `signal_type` → 400.

#### `GET /v1/demand/report[?since=YYYY-MM-DD][&limit=N]`

Collective-wide capability-gap report (FR24). `since` defaults to the beginning of time; `limit` defaults to 20 (max 200). `score = 2·probe_all_declined + discover_empty` drives the ordering.

```json
{
  "collective_scope": true,
  "since": "2026-05-01T00:00:00Z",
  "distinct_gaps": 1,
  "gaps": [
    { "query": "legal advice on a contract", "sample_query": "Legal advice on a contract",
      "total": 5, "probe_all_declined": 4, "discover_empty": 1, "score": 9,
      "first_seen": "…", "last_seen": "…" }
  ]
}
```

#### `GET /v1/suggestions[?min=N][&limit=N]`

Per-Partner suggestions from the **caller's own** recurring unmatched demand (FR25). `min` defaults to 2, `limit` to 10 (max 100). Each suggestion: `{ pattern, sample_query, occurrences, probe_all_declined, discover_empty, prompt, action: "try_agent" | "build_or_request", last_seen, matching_agents?: [{ agent_id, name, description }] }`.

#### `GET /v1/projects/suggestions[?since=][&min=N]`

Suggests creating a project when the caller's recent work spans ≥ `min` (default 2, max 20) distinct other Partners (FR23). `since` defaults to the last 30 days. `{ suggested, since?, suggestion?: { partners: [{ partner_id, username, interactions }], agents: [{ agent_id, name, owner_username, interactions }], total_interactions, rationale } }`.

## Registry (`:7101`)

Partner Workspace + Agent registry, RBAC decision point, and the plugin/skill/store source of truth. **The entire mux is JWT-validated** (partner JWTs + member session tokens); the exceptions are the public reads (`/health`, `/v1/public/collective`, `/v1/marketplace.json`, `/v1/partners/{username}/marketplace.json`, `/v1/agents/{id}/bundle`, `/v1/invitations/accept`; the two listings and the bundle also read a token when one is sent), the `/git/*` endpoints (HTTP Basic + PAT, which refuse an `evals:run` token), and `/v1/internal/*` (call-token, verified in-handler).

Handlers resolve the collective from the JWT (legacy fallback: `?collective_id=<slug>`). Permission slugs below are checked via the RBAC store at a scope (`collective`, `workspace`, `project`, `channel`).

### Health

`GET /health` → `{ "service": "registry", "status": "ok" }`, or **503** `status: "db_unreachable"`.

### Agents

**Who gets `system_prompt` and `runtime_url`.** Only a member who can edit the agent: a Partner who owns it, or holds `agent:edit` on its workspace, or, for a collective-owned agent, holds `agent:manage_collective`. Being allowed to ask an agent does not give either. Everyone else gets neither key (not an empty string). `hosted` says whether the agent runs on its own runtime, without saying where. The gateway reads both through the [internal agent read](#internal-agent-read).

**Who gets `system_prompt` in a published bundle.** The same members who can edit the agent. Everyone else gets no `system_prompt` key. The bundle carries no access list.

| Route | Auth | Behaviour |
|---|---|---|
| `GET /v1/agents[?q=&limit=&offset=]` | member | Text-search over name/description (ILIKE). Bare array of `agent` without `system_prompt` or `runtime_url` (for every caller, the owner included); paginates per ADR-0139 (`Link: …; rel="next"`, opt-in `X-Total-Count`). An Associate sees only agents shared with them on an active project |
| `GET /v1/agents/{id}` | member | One agent: `{ agent_id, name, description, classification, owner_scope, owner_partner, owner_username, system_prompt?, response_field, runtime_url?, hosted, withdrawn_at?, requires_approval, plugin_id?, frontmatter?, risk_level?, preferred_model? }`. 404 if missing or withdrawn, or an Associate has no share of it |
| `GET /v1/agents/{id}/access` | member | `{ agent: {…}, access: { allowed, level: "owner"\|"full"\|"bounded"\|"denied", reason } }`. **The caller is resolved from the verified token** (ADR-0031). For an Associate, 404 unless the agent is shared with them or the decision allows them |
| `PATCH /v1/agents/{id}` | `agent:write` | Update agent fields |
| `DELETE /v1/agents/{id}` | owner | Delete agent. **409** if it has history (questions, reviews, discussions and other records that refer to it); nothing is removed. Withdraw it instead. Its eval suite and eval runs are not history: they are deleted with it. Also **409** while it is a scheduling front desk (schedule `confirmation_mode: agent`): change the mode to `human` or `auto` with [`PUT /v1/schedule/settings`](openapi/gateway.yaml), then delete. No withdrawal is needed for that |
| `PUT /v1/agents/{id}/runtime` | owner | Set `runtime_url` (Partner-hosted runtime) |
| `POST /v1/agents/{id}/withdraw` | owner | Terminal withdrawal (EU AI Act): stamps `withdrawn_at`, unpublishes, notifies callers. **202** |

### ACLs

| Route | Auth | Behaviour |
|---|---|---|
| `GET /v1/agents/{id}/acls` | `agent:acl_edit` | `{ agent_id, acls: [{ subject, level }] }`. Subjects: `open`, `collective`, `partner:<uuid>`; levels: `full`, `bounded`, `denied` |
| `PUT /v1/agents/{id}/acls` | `agent:acl_edit` | Atomic replace + audit row (`reason` optional in body) + `acl.changed` outbox event. `{ status, agent_id, count }` |
| `POST /v1/agents/{id}/acls/preview` | `agent:acl_edit` | Dry-run diff of a proposed set against every collective Partner: `{ agent_id, diff: [{ partner_id, username, before_level, after_level, before_reason, after_reason, changed }] }` |
| `GET /v1/agents/{id}/acls/effective` | `workspace:read` | Flattened per-Partner resolution: `{ agent_id, effective: [{ partner_id, username, level, reason, allowed }] }` |
| `GET /v1/agents/{id}/acls/history` | `workspace:read` | Audit trail (≤200 rows): `{ agent_id, history: [{ id, changed_at, changed_by_id, changed_by_username, reason, before_snapshot, after_snapshot }] }` |
| `POST /v1/agents/{id}/access/test` | `workspace:read` | Explain one caller's resolution: body `{ caller? , caller_username? }` → `{ …decision…, path: [{ step, matched, detail }] }` |

ACL resolution order is documented in [`schema.md#agent_acls`](../architecture/schema.md).

### RBAC

| Route | Auth | Behaviour |
|---|---|---|
| `GET /v1/permissions/check?partner_id=&permission=&scope_type=&scope_id=` | member | The central RBAC decision read — the gateway's `perms` seam calls this instead of hand-rolling SQL (ADR-0086). → `{ "allowed": <bool> }` |
| `POST /v1/partners/{username}/roles` | `collective_admin:grant` (collective scope) or `workspace_admin:grant` (workspace scope) | Body `{ role_slug, scope_type: "workspace"\|"collective", scope_id? }`. The path key accepts a username or a raw partner UUID. Collective-scoped grants derive `scope_id` from the JWT, never the request |
| `GET /v1/partners/{username}/roles` | self, or `collective_admin:grant` | Bare array of `{ role_slug, scope_type, scope_id }` |
| `DELETE /v1/partners/{username}/roles/{slug}?scope_type=&scope_id=` | same as assign | `{ status, removed: <int> }` |

### Billing policy

| Route | Auth | Behaviour |
|---|---|---|
| `GET /v1/billing/policy` | `billing:read` (collective) | `{ collective_id, method: "even"\|"usage_proportional"\|"agent_owner", markup_multiplier, collective_key_markup, partner_key_markup, concierge_cost_allocation: "even"\|"per_caller", currency }` (defaults if unconfigured: markup 1.0, key markups 0, concierge even — ADR-0118) |
| `PUT /v1/billing/policy` | `billing:configure` | Upsert; validates method enum + non-negative markups + concierge allocation enum. Omitted `markup_multiplier` defaults to 1.0 (pass-through) |

### Members + partners

| Route | Auth | Behaviour |
|---|---|---|
| `GET /v1/admin/members` | admin | Every Partner + their collective-scoped roles. Paginated |
| `POST /v1/admin/members/{partner_id}/deactivate` | admin, not self | `{ reason_category, reason_note? }` → `{ status }`. `reason_category` is `voluntary_departure`, `misconduct`, `inactivity`, `gdpr_request` or `other`. **400** `unknown_reason_category` for any other value, before anything changes |
| `GET /v1/members` | member | Directory for pickers: `{ members: [{ partner_id, username, display_name, profile_visibility }], … }`. **Private profiles filtered out** unless caller is self or admin (FR69) |
| `PATCH /v1/partners/{username}` | self or admin | `{ display_name?, profile_visibility?: "public"\|"collective"\|"private" }` |
| `GET /v1/public/collective` | **none** | FR71 public showcase: `{ name, tagline, agents: [{ name, owner_username, description, classification }] }` — public-visibility partners + open-ACL agents only. 404 if the profile is disabled |
| `PATCH /v1/admin/collective/public-profile` | admin | `{ public_profile_enabled, public_tagline }` |
| `GET/PUT /v1/partners/{username}/profile` | read: member; write: self | `{ availability, skills[], contact, bio }` |
| `GET/PATCH /v1/partners/{username}/onboarding` | self | Onboarding progress state |
| `GET/PUT /v1/me/consent` | caller-scoped — **no admin override** (ADR-0056) | `{ preferences: [{ basis: "analytics"\|"training", granted }] }` |
| `GET/PUT /v1/me/preferences` | caller-scoped | Allowlisted UI keys (`onboarding.dismissed`, `stream.filters`, `drawer.state`); unknown key → 400, no partial writes |
| `POST/GET /v1/partners/{username}/deletion-requests` | self | GDPR erasure (FR76, ADR-0075): create returns a receipt; the deletion worker hard-deletes asynchronously |

### Forums admin

| Route | Auth | Behaviour |
|---|---|---|
| `POST /v1/forums` | `channel:create` (collective) | `{ slug, name, description? }` → `{ status, forum_id }`. The creator is granted `channel.owner` at the forum scope |
| `POST /v1/forums/{id}/slack-bind` | `channel:manage` (collective) | Legacy direct Slack bind: `{ slack_channel_id }` |
| `POST /v1/forums/{id}/archive` | `channel:manage` at the **forum** scope (owner) **or** collective scope (admin) | Soft-delete (`archived_at`; row retained for audit/retention). Idempotent. 403 if neither gate passes |

### Admin reads

| Route | Auth | Behaviour |
|---|---|---|
| `GET /v1/admin/channels` | admin | Every notification channel + delivery-health rollup |
| `GET /v1/admin/audit` | admin | Collective-wide ACL audit trail (≤100 rows) |
| `GET /v1/admin/external-identities` | admin | `{ held, released }`: proofs of external handles held by deactivated members (email, and collective-owned integrations only), and the last 100 releases |
| `POST /v1/admin/external-identities/{id}/release` | admin | Ends the proof so another member can prove the handle, and leaves the member the link, not proven. Messages already credited stay credited. 404 if not held here; 409 if the member is active; releasing again changes nothing |

### Delivery routes

Where a member is reached outside the bell ([ADR-0122](../architecture/adr/0122-notification-routing-one-model.md)). A route needs no proof.

| Route | Auth | Behaviour |
|---|---|---|
| `GET /v1/partners/{username}/carriers?adapter=` | self | `{ carriers: [{ id, name, scope }] }`: the integrations that can carry a route, or hold a handle, for the adapter |
| `POST /v1/partners/{username}/delivery-routes` | self | `{ adapter, carrier_id, address }` → `{ status, route_id }`. 400 when the carrier is not available for the adapter |
| `GET /v1/partners/{username}/delivery-routes` | self | `{ routes: [{ route_id, adapter, address, carrier_id?, carrier_name, enabled, created_at }] }` |
| `PATCH /v1/delivery-routes/{id}` | owner | `{ enabled }` toggle. 404 if not yours |
| `DELETE /v1/delivery-routes/{id}` | owner | 404 if not yours |
| `POST /v1/delivery-routes/{id}/test` | owner | Queues a test notification for this route. 400 when disabled or without a carrier |

### Identity links

A link records that a member says an external handle is theirs. It credits them with nothing until it is proven. Links are served by the registry, proofs by the gateway.

| Route | Auth | Behaviour |
|---|---|---|
| `POST /v1/partners/{username}/identity-links` | self | `{ adapter: "slack"\|"github"\|"jira"\|"email", address, integration_id? }` → `{ status, identity_id }`. `slack`, `github` and `jira` must name an integration the member may use; an email link names none, and one sent with it is ignored. 400 otherwise. Always starts not proven. Another member's link to the same handle is not a conflict; making your own again returns the same id |
| `GET /v1/partners/{username}/identity-links` | self | `{ identities: [{ identity_id, adapter, address, integration_id?, integration_name?, created_at, state, proven_at? }] }`, `state` one of `proven`, `not_proven`, `waiting` (a code or line is still usable), `held` (another member has already proven the handle) |
| `DELETE /v1/identity-links/{id}` | owner | Removes the link. A proven one is ended, which frees the handle; messages already credited stay credited. 404 if not yours |
| `POST /v1/identity-links/{id}/proof` | owner | Starts a proof → `{ status, method, expires_at, line? }`. `method: "code"` (slack, email): an 8-character code is sent to the handle, valid 15 minutes. Slack takes a member id (`U…`/`W…`), never a channel; email always goes through the notification sender (409 when none is set). `method: "comment"` (github, jira): post `line` as a new comment from the handle, within 60 minutes, on any issue or discussion the integration's webhook covers (400 when it has no webhook secret). A new code or line cancels the earlier one. 429 past 5 an hour for a member, or 10 for a handle |
| `POST /v1/identity-links/{id}/proof/confirm` | owner | `{ code }` → `{ status }`. Five wrong codes end a code. 400 wrong code or none waiting; 409 `already proven by another member`, said only once the code is right. A line needs no call: the comment proves the link and is not copied into Collective, and the link's `state` shows the result |

A proof counts only on the integration it was made through (email: in the collective). Changing a Slack, GitHub or JIRA integration's address, or giving a Slack integration a token not confirmed as the same team, ends its proofs: each member keeps the link, not proven, and active members get an `external_identity_ended` notification. Such a change to a GitHub or JIRA integration's address also clears its `webhook_secret` unless the request sends a different one, so deliveries are answered 401 until one is set.

### Workspaces

| Route | Auth | Behaviour |
|---|---|---|
| `GET /v1/workspaces` | member | Workspaces the caller holds a role on + public ones. Rows include `my_role` |
| `POST /v1/workspaces` | member | `{ slug, display_name, description? }`; caller becomes owner; one owned workspace per Partner. 409 collision/already-owns |
| `GET /v1/workspaces/{slug}` | `workspace:read` or `public` | Workspace record |
| `PATCH /v1/workspaces/{slug}` | `workspace:edit_meta` | `{ display_name?, description?, public? }` |
| `DELETE /v1/workspaces/{slug}` | `workspace:delete` | Refuses if active in the last 30 days unless `?force=true` (409). Always refuses while agents, agent drafts or integrations remain (409) |
| `POST /v1/workspaces/{slug}/transfer` | `workspace:transfer` | `{ new_owner_username }`; atomic owner-role swap |
| `GET /v1/workspaces/{slug}/members` | `workspace:read` | `{ members: [{ partner_id, username, display_name, role_slug, role_name }] }` |
| `POST /v1/workspaces/{slug}/members` | `workspace_admin:grant` | `{ username, role_slug }` |
| `DELETE /v1/workspaces/{slug}/members/{username}` | `workspace_admin:grant` | 409 if removing the sole owner |
| `GET /v1/workspaces/{slug}/agents` | `workspace:read` | Agents in the workspace |
| `POST /v1/workspaces/{slug}/agents` | `agent:create` | `{ name, description?, classification? ("assistant"\|"consultant"), system_prompt?, response_field? (default "answer"), runtime_url?, requires_approval?, risk_level? ("low"\|"medium"\|"high"\|"critical"), preferred_model? }` → `{ status, agent_id }`. **No initial ACLs — fail-closed**; open access via `PUT /acls`. 409 name collision |

### Network, cards + messages (ADR-0077)

| Route | Auth | Behaviour |
|---|---|---|
| `GET /v1/workspaces/{slug}/network` | `network:manage` | The introducer's durable associate edges: `{ network: [{ id, workspace_id, member_id, introducer_id, tier, status, annotation }] }` |
| `GET /v1/me/introducer` | self | The associate's inbound edge ("who brought me on board"). 404 if none |
| `PATCH /v1/network/{edge_id}` | `network:manage` | `{ annotation }` |
| `DELETE /v1/network/{edge_id}` | `network:manage` | Removal **cascade-revokes** the introducer's project shares/memberships for this associate: `{ status, revoked_shares }` |
| `GET/POST /v1/network/{edge_id}/messages` | edge participants only | 1:1 messages on the edge (FR78). POST `{ body }`; recipient is the other party |
| `GET /v1/workspaces/{slug}/cards` | `network:manage` | The Partner's private rolodex: `{ cards: [{ id, name, skills[], availability, contact, annotation, created_at }] }` |
| `POST /v1/workspaces/{slug}/cards` | `network:manage` | Create card (a contact, not a user) |
| `PATCH /v1/cards/{id}` / `DELETE /v1/cards/{id}` | `network:manage` (card's workspace) | Update / remove |

### Nominations + invitations

| Route | Auth | Behaviour |
|---|---|---|
| `POST /v1/workspaces/{slug}/nominations` | `membership:nominate` | `{ username, rationale }` — nominate an associate for full Partner tier. 409 not nominatable |
| `GET /v1/nominations[?status=]` | `membership:approve` (collective) | Pending/approved/declined nominations |
| `POST /v1/nominations/{id}/approve` | `membership:approve` | Promotes to Partner: `{ status, workspace_id, tier: "partner" }`. 409 already resolved |
| `POST /v1/nominations/{id}/decline` | `membership:approve` | 409 already resolved |
| `POST /v1/workspaces/{slug}/invitations` | `network:invite` | `{ card_id, onboarding_context?, ttl_hours? }` → `{ status, invitation_id, token }` — raw token returned **once**, only its hash stored. 409 card not active |
| `GET /v1/workspaces/{slug}/invitations` | `network:invite` | `{ invitations: [{ id, created_by, card_id, status, created_at, expires_at }] }` |
| `POST /v1/workspaces/{slug}/invitations/{id}/revoke` | `network:invite` | 409 nothing pending |
| `POST /v1/invitations/accept` | **none** (the token is the credential) | `{ token, username, display_name }` → mints the partner row + associate edge; returns identity for the gateway to wrap in a member session. 404 unknown/expired token (silent); 409 username taken / invitation used |

### Projects (ADR-0045/0077)

| Route | Auth | Behaviour |
|---|---|---|
| `GET /v1/projects` | member | Projects the caller is a member of (rows include `my_role`) |
| `POST /v1/projects` | member (bootstrap — no permission gate) | `{ slug, display_name, description? }`; caller becomes `project.owner`. 409 slug collision |
| `GET /v1/projects/{slug}` | `project:read` | `{ project, partner_members, agent_members }` |
| `PATCH /v1/projects/{slug}` | `project:edit_meta` | `{ display_name?, description? }` |
| `POST /v1/projects/{slug}/archive` | `project:archive` | Atomic close + **cascade-revoke of shares**: `{ status, revoked_shares }` |
| `POST /v1/projects/{slug}/members` | `project_admin:grant` | `{ username, role_slug: "project.owner"\|"project.member" }` |
| `DELETE /v1/projects/{slug}/members/{username}` | `project_admin:grant` | 409 sole owner |
| `POST /v1/projects/{slug}/agents` | `project_admin:grant` | `{ agent_id }` |
| `DELETE /v1/projects/{slug}/agents/{id}` | `project_admin:grant` | `{ status, removed }` |
| `GET /v1/projects/{slug}/shares` | `project:read` | Agent shares into the project: `{ shares: [{ id, agent_id, member_id, member_username, level, created_by, created_at }] }` |
| `POST /v1/projects/{slug}/shares` | `project:contribute` + caller **owns** the agent | `{ agent_id, member_username, level: "full"\|"bounded" (default bounded) }`. The share lapses when the project closes |
| `DELETE /v1/projects/{slug}/shares` | same | Body `{ agent_id, member_username }` |

### Agent drafts (builder wizard)

| Route | Auth | Behaviour |
|---|---|---|
| `POST /v1/workspaces/{slug}/agent-drafts` | `agent:create` | Empty draft → `{ status, draft_id, current_step: 1 }` |
| `GET /v1/workspaces/{slug}/agent-drafts` | owner (partner-private) | Caller's drafts, recent first |
| `GET/PATCH/DELETE /v1/agent-drafts/{id}` | owner (silent 404 to others) | PATCH merges `{ draft: {…}, current_step? }` into the JSONB |
| `POST /v1/agent-drafts/{id}/save` | `agent:create` | Atomically creates the agent + ACL rows + audit, deletes the draft → `{ status, agent_id }`. 409 name collision |

### Plugins + skills (ADR-0062)

| Route | Auth | Behaviour |
|---|---|---|
| `POST /v1/workspaces/{slug}/plugins` | `plugin:write` | `{ name, description, version? }` |
| `GET /v1/workspaces/{slug}/plugins` | `plugin:read` | List plugins |
| `GET /v1/plugins/{id}` | `plugin:read` | Includes `primary_agent_id` |
| `PUT /v1/plugins/{id}` | `plugin:write` | Update name/description/version |
| `PATCH /v1/plugins/{id}/primary-agent` | `plugin:write` | `{ agent_id }` |
| `POST /v1/plugins/{id}/skills` | `skill:write` | `{ name, frontmatter?, body }` — spec-validated (ADR-0081, returns `warnings`), body encrypted at rest. A skill's name is unique in its workspace, both its working copy's and its live version's: every create, rename, import, install or make-live that would repeat one answers 409 (ADR-0186 §2) |
| `GET /v1/plugins/{id}/skills` | `skill:read` | List skills (no bodies) |
| `GET /v1/skills/{id}` | `skill:read` | The working copy with decrypted body; `lifecycle` is the **live** version's grade + shield; `versions` = `{ live: {version_id, seq}, draft: {version_id, seq, lifecycle} \| null, unpublished_changes, can_publish }` (ADR-0186); `revision` changes with every save of the working copy |
| `GET /v1/skills/{id}/agents` | `skill:read` | Agents the skill is attached to |
| `PUT /v1/skills/{id}` | `skill:write` | Update the working copy — agents keep running the live version until it is made live. 409 `name_taken` for a rename onto another skill's name. Send `revision` (from the read) to save only if nobody saved since: 409 `stale`, and nothing is saved |
| `GET /v1/skills/{id}/versions` | `skill:read` | Versions newest first: `{ id, seq, name, parent_version_id, created_by, created_at, note, is_live, is_draft, grade }` (ADR-0139 offset pages) |
| `GET /v1/skills/{id}/live-history` | `skill:read` | Live switches newest first: `{ from_version_id, from_seq, to_version_id, to_seq, actor_kind, actor_id, actor_username, reason, occurred_at }` |
| `POST /v1/skills/{id}/live` | `skill:publish` (collective skill: `agent:manage_collective`) | `{ version_id?, reason? }` — no `version_id` freezes the working copy and makes it live; a `version_id` rolls back to it. → `{ live_version_id, live_seq, previous_version_id, changed }`; 404 for a version of another skill; 409 for an imported skill whose version has no clean security scan of its own content (ADR-0152 §3), or `name_taken` when another skill of the workspace holds that version's name |
| `DELETE /v1/skills/{id}` | `skill:write` | Delete |
| `GET/POST /v1/agents/{id}/skills` | `skill:read` / `skill:write` | List / attach (`{ skill_id }`) |
| `PATCH /v1/agents/{id}/skills/{skill_id}` | `skill:write` | `{ enabled }` toggle |
| `DELETE /v1/agents/{id}/skills/{skill_id}` | `skill:write` | Detach |
| `GET /v1/agents/{id}/bundle/members` | `plugin:read` | Other agents sharing the agent's plugin, without withdrawn ones. A hidden one carries `hidden_at` and is not in the plugin's bundle |
| `POST /v1/agents/{id}/bundle/members` | `plugin:write` | `{ agent_id }` — co-bundle another agent |
| `DELETE /v1/agents/{id}/bundle/members/{other_id}` | `plugin:write` | Remove from bundle |
| `POST /v1/agents/{id}/plugin/ensure` | `plugin:write` | Idempotent create-or-reuse → `{ plugin_id }` |
| `POST /v1/workspaces/{slug}/skills` | `skill:write` | Standalone workspace skill |
| `GET /v1/workspaces/{slug}/skills` | `skill:read` | Workspace skill library (rows may carry `plugin_id`/`plugin_name`) |

The gateway's skill routes (evals, description improvement, Gold, routing candidates, security scans, and `POST /v1/skills/draft-from-transcript` in `append` mode) share one permission check. Reading needs `skill:read` on the skill's workspace. Changing anything, spending money or returning model output based on the skill needs `skill:write` on that workspace, or `collective:admin`; for a skill in the collective-owned workspace it needs `agent:manage_collective` instead. A refusal answers **404**. A run or scan is readable only through the skill it belongs to. Where a collective's routing sweeps are platform-approved, accepting a sweep needs platform model admin instead.

A Gold enrollment has a second rule. Only the enrolling member, with write access, may add a model, raise the cap, shorten the cadence, resume paused checks or enroll the skill again; anyone else gets **403**. Members with write access may pause, lower the cap, lengthen the cadence, remove a model and un-enroll, and the enrolling member may do those even without write access; `PATCH` returns the enrollment only to a caller with read access, and `{"status":"updated"}` otherwise. `GET /v1/skills/{id}/gold` carries `can_raise` for the caller ([Gold](../feature-reference/gold-continuous-regression.md#who-may-change-the-spend)).

### Who pays for evals (ADR-0156 §4)

The setting covers an eval run a member starts, for a skill or an agent (ADR-0177 §8).

| Route | Auth | Behaviour |
|---|---|---|
| `GET /v1/evals/settings` | any member | `{ eval_payer }`: `member` (default) or `collective` |
| `PUT /v1/evals/settings` | `billing:configure` | Body `{ eval_payer }`. 400 for any other value; 403 `{ status: "denied", reason }` without the permission |

`GET /v1/skills/{id}/evals/estimate?tier=bronze|silver|gold` shows a skill run's cost before it starts (skill write access). `silver` takes `target_vendor` and `target_model`; `gold` takes `target_id` (**400** if it is missing or is not an id). It answers `{ tier, amount_usd, price_status, answer_model, grading_model, payer, key_source, basis, cases, estimate_code }`. `amount_usd` is null and `price_status` is `no_price_set` for a model with no price. `grading_model` is null for Bronze. `basis` is `length` or `last_run`. It answers 409 when there is no usable key.

A skill run a member starts must carry `estimate_code` in the body, on `POST /v1/skills/{id}/evals/runs` (Bronze and Silver) and `POST /v1/skills/{id}/gold/targets/{target_id}/run`:

| Answer | When | Body |
|---|---|---|
| **428** | No `estimate_code` was sent. Nothing runs: get an estimate first. Bronze with no usable key is the exception, below | `{ error }` |
| **409** | The suite, the model, the payer or the key that pays has changed since the estimate. Nothing runs | `{ error, estimate }`, with the new estimate and its code |

With no usable key, Bronze does not check the code, as there is no estimate to take one from. It calls no model: it answers **409** with the key reason or, for a skill that fails the spec, **200** with `status: failed`, and records that result.

Scheduled Gold runs and routing sweeps have no member to show an estimate to, and need no code. Agent eval runs have their own estimate, under [Agent evals](#agent-evals-adr-0177).

An agent eval run does not start either when there is no usable model key: **409** with the reason. It needs a key for the model that answers, unless the agent runs on its Partner's own runtime, and one for the judge when a case has assertions. A run in an agent's run list, and a polled run, carry `payer`, which is absent on a run from before it was stored.

In a polled skill run each case that failed with the skill carries `reason`: what stopped the model answering, or each check and assertion it did not meet. A Bronze run has no cases; one that did not pass carries `reason` on the run itself.

A finished run in the eval history carries `cost: { status, actual_usd }`. `status` is `final`, `pending` (the usage ledger is not complete yet), `no_price_set` or `not_recorded` (a run from before costs were recorded, or one that stopped before it recorded its calls); `actual_usd` is set only when `final`.

`POST /v1/skills/{id}/evals/runs` and `POST /v1/skills/{id}/gold/targets/{target_id}/run` answer **409** with the reason when there is no usable model key; the run does not start. A Bronze result and a run in the eval history carry `payer`, which is absent where no payer was chosen (an earlier run, a routing sweep or a scheduled Gold run).

#### Maximum cost of a run

Every run a member starts takes an optional `max_cost_usd` beside `estimate_code`: on `POST /v1/skills/{id}/evals/runs`, `POST /v1/skills/{id}/gold/targets/{target_id}/run` and `POST /v1/agents/{id}/evals/runs`. The run is refused with **409** `{ error, estimate }`, and costs nothing, when the estimate is higher than the maximum or is not known; `error` says whether a model has no price or the answers come from a Partner's own runtime. **400** for a value that is not a number of 0 or more.

The maximum is compared with the estimate only. It is not a spending limit: a run that costs more than its estimate is not stopped.

### Evals token (ADR-0198)

An access token with scope `evals:run` is sent as `Authorization: Bearer cpt_…` to these gateway routes, and to no other: `GET …/evals/estimate`, `POST …/evals/runs`, `GET …/evals/runs` and `GET …/evals/runs/{run_id}`, under `/v1/skills/{id}` and `/v1/agents/{id}`.

- The request acts as the member who made the token, who must be active and able to run those evals (edit the agent, or write to the skill), for reading runs too.
- A run start must carry `max_cost_usd`: **400** without it.
- **401** for a token that is revoked, ended, of another scope or of a deactivated member. Every other route answers an evals token as it answers an unknown credential.
- A run started with a token carries `token_id` and `token_name` in the list and read answers.

Anyone who holds the token can start runs until it ends or is revoked, and spend the payer's money, and can read what a run stores. The maximum cost does not stop this, because the caller states it.

### Suites you may run

| Route | Auth | Behaviour |
|---|---|---|
| `GET /v1/evals/suites[?limit=&after=]` | member | The skills and agents that have evals and whose evals the caller may run (a skill they can write to, an agent they can edit), by name: a bare array of `{ kind, id, name, cases, last_run? }`. `kind` is `skill` or `agent`; `last_run` is `{ run_id, tier?, status, created_at }`, `tier` for a skill. Paginates per ADR-0139 (`Link: …; rel="next"`) |

### Publishing + marketplace

| Route | Auth | Behaviour |
|---|---|---|
| `POST /v1/agents/{id}/publish` / `…/unpublish` | owner | Marketplace visibility toggle |
| `GET /v1/agents/{id}/bundle` | optional | The agent's bundle. `system_prompt` only for a member who can edit the agent. **404** `agent not published` when unpublished or withdrawn; also, except to those members, when hidden, when the owner is deactivated, and signed out when the owner's profile is not `public` |
| `GET /v1/marketplace.json` | optional | The collective's marketplace index, without hidden agents or deactivated owners' agents. Signed out, only owners with a `public` profile |
| `GET /v1/partners/{username}/marketplace.json` | optional | One Partner's published agents, under the same rules. A Partner not shown to the caller lists nothing, like an unknown username |

### PATs + git (ADR-0062)

| Route | Auth | Behaviour |
|---|---|---|
| `POST /v1/workspaces/{slug}/tokens` | `token:write` | `{ name, scope? ("workspace:read" (default), "workspace:write" or "evals:run"), expires_at? }`, `expires_at` required for `evals:run`, at most 90 days ahead; **400** for another scope or end date → **201** `{ token: "cpt_…", id, name, scope }` — plaintext shown once |
| `GET /v1/workspaces/{slug}/tokens` | `token:write` | `{ tokens: [{ id, name, scope, created_at, expires_at }] }` |
| `DELETE /v1/workspaces/{slug}/tokens/{id}` | `token:write` | Revoke |
| `GET /git/.well-known/signing-key` | none | Base64 Ed25519 bundle-signing public key; 404 if unconfigured |
| `GET /git/{collective}/{slug}/{plugin_id}/info/refs?service=git-upload-pack` | HTTP Basic + PAT | Git smart-HTTP advertisement. The synthetic repo is assembled on the fly from live DB state (skills decrypted, frontmatter → YAML, signed CHECKSUMS). One repository per plugin. `{collective}` must be the slug of the PAT's collective (tenancy still resolves from the PAT) and `{plugin_id}` a plugin of workspace `{slug}`: otherwise **404** |
| `POST /git/{collective}/{slug}/{plugin_id}/git-upload-pack` | HTTP Basic + PAT | The packfile. **422** if a skill fails spec conformance (actionable message) |
| `GET /git/{collective}/{slug}/{plugin_id}?format=zip` | HTTP Basic + PAT | The same bundle as a ZIP download, named after the bundle's manifest |
| `/git/{collective}/{slug}` and its `info/refs`, `git-upload-pack` | none | The former address, which named no plugin: **404** with one line saying to copy the address from the plugin's page |

### Stores (ADR-0079/0082/0085)

Backends: `native` (bytes inline, AES-256-GCM at rest), `github-repo` (read/reference only), `s3` (partner-brings-bucket, read-write). Items are `file` or `link`. Bindings come in two grains — whole **store** or single **item** — into context kinds `collaboration | project | review | consultancy | agent | skill`.

| Route | Auth | Behaviour |
|---|---|---|
| `POST /v1/workspaces/{slug}/stores` | workspace owner | `{ name, backend? , repo?, partner_integration_id? }` → **201**. 409 name collision |
| `GET /v1/workspaces/{slug}/stores` | owner | List |
| `PATCH /v1/stores/{id}` | owner | `{ name }` rename. 409 collision |
| `DELETE /v1/stores/{id}` | owner | Cascades items + bindings |
| `POST /v1/stores/{id}/items` | owner | Multipart file (≤25MB → 409/413) or JSON `{ title?, url }` link. `github-repo` stores refuse writes |
| `GET /v1/stores/{id}/items` | owner **or bound party** | `{ items, backend }`; `github-repo` lists live through the backend (502 on backend failure) |
| `GET /v1/items/{id}` | owner or bound party | `{ id, store_id, kind, title, url?, backend_key?, size_bytes, content_type?, created_at, created_by }`. Silent 404 |
| `GET /v1/items/{id}/content` | owner or bound party | Streams bytes (native/s3); links return `{ kind: "link", url }` |
| `DELETE /v1/items/{id}` | owner | `{ status, removed_references }` — reports cascaded item-grain bindings |
| `POST /v1/stores/{id}/bindings` | owner | `{ grain: "store"\|"item", item_id?, context_kind, context_id }`. Agent bindings need double ownership (store + agent); skill bindings need the skill in the store's workspace. 409 already bound |
| `GET /v1/stores/{id}/bindings` | owner | List |
| `DELETE /v1/bindings/{id}` | owner (via the binding's store) | Unbind |
| `GET /v1/contexts/{kind}/{id}/stores` | party to the context | A party's view of a context's store payload (silent 404 to non-parties). `{kind}` ∈ `collaboration\|project\|review\|consultancy` |
| `GET /v1/me/store-contexts` | self | Distinct `(kind, id)` contexts touched by the caller's own stores |
| `GET /v1/agents/{id}/stores` | agent owner | The **runtime grain** (ADR-0082): stores live to the agent at runtime |
| `GET /v1/skills/{id}/stores` | skill owner | The **packaging grain** (ADR-0085): crates that ship in every YNH bundle carrying the skill |

### Internal agent read

#### `GET /v1/internal/agents/{id}/access`

**Internal, call-token only**: how the gateway reads an agent it is about to run. The handler verifies a collective-signed call-token with audience `collective:internal/agent-run` against the gateway JWKS; the collective and the calling member come from its claims. A member's token is refused (401).

**Response (200):** the `{ agent, access }` shape of `GET /v1/agents/{id}/access`, with `system_prompt` and `runtime_url` only when `access.allowed` is true. No Associate visibility filter: the decision answers. **404** if the agent is missing or withdrawn.

### Internal evals token check (ADR-0198)

`POST /v1/internal/evals-tokens/check` with `{ token }`, called by the gateway with a call-token (audience `collective:internal/evals-token`). **200** `{ token_id, token_name, partner_id, username, collective_id, collective_slug }`; **404** when there is no usable `evals:run` token.

### Internal parties read (ADR-0084)

#### `GET /v1/internal/contexts/{kind}/{id}/parties`

**Internal, call-token only** — the one front door for "who are the parties to this context?", so other services stop hand-rolling membership SQL (the gateway's ticket source-anchor gate rides this). Bypasses the partner-JWT middleware; the handler verifies a collective-signed call-token with audience `collective:internal/parties` against the gateway JWKS. Fails closed (401) when the verifier is unavailable.

`{kind}` ∈ `collaboration | project | review | consultancy | discussion`, resolved on **public ids only**: ask `outbox_id`, `projects.id`, `review_threads.id`, `consultancy_engagements.id`, `discussions.id`.

**Response (200):** `{ "parties": ["<partner-uuid>", …] }` — ask: caller + owner; project: every partner with a project-scoped role; review: asker + target; consultancy: provider + client; discussion: starter + distinct partner authors.

**404** for absent context **or** unknown kind (silent — never confirm existence). Tenant-isolated via the collective claim in the token.

## Concierge (`:7200`)

Discovery + brokerage. JWT-validating proxy in front of the gateway and registry (the token is forwarded upstream on every call), plus the Claude-driven chat orchestration. Holds **no Postgres connection** (ADR-0034).

Every route but `/health` needs a token; a refused request is answered **401** `{ status: "denied", reason }`. Refused requests are limited per address (by default 60 in 60 seconds, `CONCIERGE_REFUSED_LIMIT` and `CONCIERGE_REFUSED_WINDOW_SECONDS`): past the limit they are answered **429** with a `Retry-After` header and the same body shape. A request with a valid token is never limited, and an expired token is always answered 401.

### `GET /health`

`{ "service": "concierge", "status": "ok" }`, or **503** `status: "registry_unreachable"`.

### Discovery + brokerage

| Route | Forwards to | Notes |
|---|---|---|
| `GET /v1/concierge/discover[?q=]` | registry `GET /v1/agents` | Adds `caller` to the response. Empty results for a non-empty `q` fire a best-effort `discover-empty` demand signal |
| `POST /v1/concierge/probe` | gateway `POST /v1/interactions` (level `probe`, fan-out) | Body `{ query?, agent_ids? }`; probes explicit agents or all registered, returns `{ query, caller, candidates: […] }` ranked by confidence. Denials propagate as data. All-declined fires a `probe-all-declined` demand signal |
| `POST /v1/concierge/broker` | gateway `POST /v1/interactions` | The submission entry point for any engagement level. Same request/response/status as the gateway |
| `GET /v1/concierge/evals/suites[?limit=&after=]` | gateway `GET /v1/evals/suites` | `{ suites, nextCursor? }` |
| `GET /v1/concierge/evals/runs/{kind}/{id}/{run_id}` | gateway run read | `kind` is `skill` or `agent` |
| `GET /v1/concierge/evals/skill-draft/{id}` | registry `GET /v1/skills/{id}` | `{ skill_id, name, description, body, revision }` |
| `POST /v1/concierge/proposals/eval-run[/confirm]` | gateway estimate, then run start | Body `{ patch: { kind, id, tier?, ignore_hints? } }`. The proposal returns `{ diff, patch }` and starts nothing; confirm takes that `patch`, which holds the estimate code |
| `POST /v1/concierge/proposals/skill-draft[/confirm]` | registry skill read, then `PUT` | Body `{ patch: { skill_id, revision, name?, description?, body? } }`. The proposal saves nothing; a `revision` that is no longer current answers 409 |
| `GET /v1/members` | registry `GET /v1/members` | Directory passthrough |
| `GET /v1/agents/{id}` | registry `GET /v1/agents/{id}` | Passthrough |
| `GET /v1/gaps[?since=&limit=]` | gateway `GET /v1/demand/report` | Thin proxy |
| `GET /v1/suggestions[?min=&limit=]` | gateway `GET /v1/suggestions` | Thin proxy |

### `POST /v1/concierge/chat`

The orchestrated Concierge (ADR-0061/0078): sends the conversation to Claude with the platform's MCP tools (via the collective-mcp HTTP server) and lets the model drive discover → probe → broker. Body `{ messages: [{ role, content }], image?, conversation_id? }` → `{ result: { reply } }`; **502** on orchestration failure. `conversation_id` is stamped into `interact` payloads for ADR-0078 conversation stitching; `POST /v1/interactions` and the Concierge confirmation routes answer **400** when `payload.conversation_id` is set and is not a UUID.

### Proxies (same shapes as the gateway)

| Concierge | Forwards to gateway |
|---|---|
| `GET /v1/inbox` | `GET /v1/inbox` |
| `GET /v1/interactions` | `GET /v1/interactions` (pending approvals) |
| `GET /v1/me/interactions` | `GET /v1/me/interactions` |
| `GET /v1/interactions/{id}` | `GET /v1/interactions/{id}` |
| `GET /v1/me/recognition` | `GET /v1/me/recognition` |
| `GET /v1/questions/{id}` | `GET /v1/questions/{id}` |
| `POST /v1/questions/{id}/answers` | `POST /v1/questions/{id}/answers` |
| `GET /v1/notifications` | `GET /v1/notifications` |
| `POST /v1/notifications/{id}/seen` | `POST /v1/notifications/{id}/seen` |
| `PUT /v1/notifications/seen` | `PUT /v1/notifications/seen` |
| `GET /v1/forums` / `GET /v1/forums/{id}` | same |
| `POST /v1/forums/{id}/discussions` | same |
| `GET /v1/discussions/{id}` / `POST /v1/discussions/{id}/messages` | same |

## Meter (`:7300`)

Read-model over `usage_aggregates` + analytics. **Validates forwarded partner JWTs** (ADR-0031); billing-scoped endpoints check RBAC via the registry (ADR-0037).

### `GET /health`

`{ "service": "meter", "status": "ok" }`, or **503** `db_unreachable`.

### `GET /v1/usage[?partner=&agent=&since=&to=&status=&group_by=&format=csv&limit=&offset=]`

Joined with `partners.username` and `agents.name` for human-readable rows. An admin (`collective:admin`) sees every agent in the collective. A member sees the agents they own, their own calls to other members' agents, and collective-owned agents. This holds for every `group_by` and for CSV; filters only narrow it. A failed permission check returns `502`.

All filters optional and combinable. `group_by` rolls up by `agent | caller | owner | day | week | month | status`; `format=csv` exports.

**Response (200):**
```json
{
  "results": [
    { "caller_partner": "<uuid>", "caller_username": "kai",
      "agent_id": "<uuid>", "agent_name": "tell-me-a-joke", "owner_username": "kai",
      "period_day": "2026-05-19", "status": "ok", "interaction_count": 12 }
  ],
  "limit": 50, "offset": 0, "has_more": false
}
```

### Other reads

| Route | Auth | Behaviour |
|---|---|---|
| `GET /v1/errors/recent` | JWT | The caller's own 20 most recent non-`ok` interactions |
| `GET /v1/analytics/agents[?since=&to=]` | JWT | Per-agent analytics (escalation rate, recognition inputs). An admin (`collective:admin`) gets every agent in the collective; a member gets the agents they own and collective-owned agents |
| `GET /v1/usage/distribution[?since=YYYY-MM-DD]` | JWT + `billing:read` | Per-Partner true-cost split (`Σ computed_cost` over `llm_usage`, ADR-0118) under the collective's policy. Each partner row carries `interactions`, `cost` (billed), `true_cost`, `unpriced_calls` (their calls on a model with no price); the response carries `total_cost` (billed), `total_true_cost`, `unpriced_calls`, `unattributed_cost` / `unattributed_true_cost` (the part of those totals that no partner row carries, from usage that names no member), the policy markups + `concierge_cost_allocation`. An unpriced call adds 0 to the JSON costs; where that leaves a figure at zero, the Costs page reads **no price set** |

## Notifier (`:7400`)

Projection daemon (notifications + channel deliveries + review/consultancy expiry + SLA breach detection). HTTP surface is liveness only:

### `GET /health`

`{ "service": "notifier", "status": "ok" }`, or **503** `db_unreachable`. Read + mark-seen endpoints live on the gateway.

## Web (`:7500`)

Server-rendered Partner UI (BFF). No public JSON API beyond liveness and one ops diagnostic:

- `GET /version?token=<VERSION_PROBE_TOKEN>` — deployed-release probe. Disabled by default (**404**, indistinguishable from a missing route) unless `VERSION_PROBE_TOKEN` is set on the web service; with a matching `token` → **200** `{ "version", "commit", "branch" }` (the ldflags build stamp). Missing/wrong token → **404**, never 401.

## Logger

No HTTP surface. Outbox-draining daemon. To check its progress, query `outbox_events.processed_at`.

## Logging vs auditing convention

- **Service logs** (stderr/stdout JSON) are operational — observe latency, errors, traffic.
- **`interactions` table** is the audit log — every business event the platform agreed to.
- A response sent to a caller can be reconstructed from `interactions.response_payload` for any `interaction_id`.

## Error response shape (universal)

Every 4xx/5xx response uses the same JSON envelope:

```json
{ "status": "denied" | "error", "reason": "human-readable" }
```

The HTTP status code is the primary signal; `status` and `reason` are for tooling. The git endpoints additionally use **422** for bundle spec-conformance failures.
