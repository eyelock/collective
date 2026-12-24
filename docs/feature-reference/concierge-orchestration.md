# Tutorial 40: The Orchestrated Concierge

The Concierge drawer is the collective's front door. ADR-0058 shipped the mask — a dedicated agent the drawer talked to. This tutorial shows what replaced it: a proper orchestration layer where Claude drives the discover → probe → broker sequence using the platform's own tools (ADR-0061).

The automated twin is [`tests/e2e/40-concierge-tool-use.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/40-concierge-tool-use.sh). Steps T40.6–T40.8 require `ANTHROPIC_API_KEY` and cost real tokens; T40.1–T40.5 run in all environments.

## What changed

**Before (ADR-0058):** The web folded the conversation history into a flat prompt string and called `POST /v1/concierge/broker {concierge-agent-id}`. The concierge agent received a monologue, guessed an answer, and replied. There was no way to fetch live data mid-turn.

**After (ADR-0061):** The web sends the conversation history to `POST /v1/concierge/chat`. The concierge runs a tool-use loop over an explicit list of platform tools and lets the model decide what to call. Only the data the model actually needs is fetched.

## The tools

| Tools | What the loop does |
|---|---|
| `discover`, `list_members`, `get_agent`, `inbox`, `read_question`, `notifications`, `usage` and the `my_*` reads | Runs them straight away |
| `interact`, `ask`, `answer`, `mark_seen` | Shows a card with the recipient and the exact text; runs the call only when you confirm it |
| The propose tools (`update_my_profile`, `set_workspace_defaults` and the others) | Shows the change as a card; only you can confirm or discard it |

A card means the response carries `result.diff_card` in place of `result.reply`. See ADR-0171.

A confirm token is good once. If the platform does not accept a confirmed action, the thread shows why and the card reads *Not completed*. A hand-off that needs the agent owner's approval is reported as waiting for it. A discarded request is left out of the next turn.

## Setup

```bash
SAM_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=sam&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")
```

## 40A — The member listing proxy

The concierge now proxies `GET /v1/members` from the registry. Any authenticated collective member can list peers — this is the same endpoint the UI pickers use (Phase 4 Track B).

```bash
curl -s -H "Authorization: Bearer $SAM_TOKEN" http://localhost:7200/v1/members
```

**Expected:**

```json
{
  "members": [
    { "partner_id": "...", "username": "kai" },
    { "partner_id": "...", "username": "sam" },
    { "partner_id": "...", "username": "noor" }
  ]
}
```

Step T40.1 ✓ — members array present  
Step T40.2 ✓ — at least one username returned

## 40B — POST /v1/concierge/chat endpoint shape

The endpoint validates input and auth before calling Claude. These steps run without an API key.

```bash
# Valid request — returns a reply (keyless fallback if no API key)
curl -s -X POST http://localhost:7200/v1/concierge/chat \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"messages":[{"role":"user","content":"hello"}]}'
```

**Expected (keyless):**
```json
{
  "result": {
    "reply": "I'm running without an API key — I can see the collective's published agents and members, but I can't have a conversation right now. Check the Discover page for what's available."
  }
}
```

Step T40.3 ✓ — reply field present

```bash
# Missing messages → 400
curl -s -o /dev/null -w "%{http_code}" -X POST http://localhost:7200/v1/concierge/chat \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" -d '{}'
```

Step T40.4 ✓ — 400

```bash
# No auth → 401
curl -s -o /dev/null -w "%{http_code}" -X POST http://localhost:7200/v1/concierge/chat \
  -H "Content-Type: application/json" \
  -d '{"messages":[{"role":"user","content":"hi"}]}'
```

Step T40.5 ✓ — 401

## 40C — LLM tool-use path (requires ANTHROPIC_API_KEY)

Run with `ANTHROPIC_API_KEY=… make test-e2e-40` to exercise the full loop.

```bash
# "What agents are available?" — Claude calls discover, names the results
curl -s -X POST http://localhost:7200/v1/concierge/chat \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"messages":[{"role":"user","content":"what agents are available?"}]}'
```

Claude calls `discover`, receives the agent list (including `tell-me-a-joke`), and writes a natural-language reply.

Step T40.6 ✓ — reply mentions "joke"

```bash
# "Who is here?" — Claude calls list_members
curl -s -X POST http://localhost:7200/v1/concierge/chat \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"messages":[{"role":"user","content":"who is here?"}]}'
```

Step T40.7 ✓ — reply mentions a member name (kai / sam / noor)

```bash
# Multi-turn — pass history explicitly; the second turn builds on the first
curl -s -X POST http://localhost:7200/v1/concierge/chat \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "messages": [
      {"role":"user","content":"what agents are available?"},
      {"role":"assistant","content":"There is tell-me-a-joke."},
      {"role":"user","content":"can it handle a request?"}
    ]
  }'
```

Step T40.8 ✓ — second-turn reply is non-empty

## How the web drawer uses /v1/concierge/chat

Concierge drawer with a question and its reply.

![Concierge drawer with a question and its reply](images/concierge-orchestration-drawer-chat.png)

When the drawer has no specific target (front door mode), `handleConciergeAsk` serialises the session thread into the messages array and calls `POST /v1/concierge/chat`. When Discover points the drawer at a specific agent, the handler keeps using `POST /v1/concierge/broker` directly — the targeted-agent flow is unchanged (ADR-0058 §1).

A reply has the shape `{ "result": { "reply": "..." } }`, identical to the broker response, so `parseConciergeReply` in the web handler reads both.

## Invariants

- The concierge owns no database connection (ADR-0034). Every tool call goes through an existing HTTP service endpoint.
- RBAC and JWT forwarding happen in those endpoint handlers — the tool layer just passes the token through.
- Demand-signal emission (`detect_probe_gap`, `detect_discover_gap`) still fires inside `POST /v1/concierge/probe` and `GET /v1/concierge/discover` — a chat search passes `record_demand=false`, so its misses are not recorded.
- The seeded concierge agent (`…0004`) is kept for TermQ/CLI callers. The web front door no longer talks to it.
