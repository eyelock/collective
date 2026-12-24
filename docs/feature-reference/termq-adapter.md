# Tutorial 5: The MCP Stdio Server (collective-mcp)

`collective-mcp` is a TypeScript MCP server that exposes the Collective platform to any MCP-aware client — Claude Code, Cursor, TermQ, or any tool that can spawn a child process and speak JSON-RPC 2.0 over stdio. This tutorial walks through driving it by hand with JSON-RPC lines on stdin.

The tool catalogue (23 tools) lives in `@collective/mcp-tools` and is shared with the HTTP transport (`adapters/collective-mcp`): the tools and their arguments are the same on both.

## Setup

Full stack as in Tutorials 1–3 (`make dev` or `tools/dev/stack.sh up`, which also build `@collective/mcp-tools`), plus a fresh [Kai](./README.md#personas) token cached on disk:

> **Heads-up:** the steps below overwrite `~/.collective/token` with a fresh Kai token. If you were logged in as a different persona via the `collective` CLI, you'll be Kai after this section.

Run these from the repo root.

```bash
# Refresh the cached token (used by the MCP adapter)
KAI_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=kai&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")
mkdir -p ~/.collective && chmod 700 ~/.collective
echo "$KAI_TOKEN" > ~/.collective/token

# Build the stdio adapter
cd adapters/mcp-stdio && pnpm run build && cd ../..
```

The binary lives at `adapters/mcp-stdio/dist/index.js`; use `node adapters/mcp-stdio/dist/index.js` to run it.

## T5.1: The initialize handshake

Every MCP session starts with `initialize`. The server replies with its capabilities and version.

```bash
cat > /tmp/in <<'EOF'
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"tutorial","version":"0"}}}
EOF
node adapters/mcp-stdio/dist/index.js < /tmp/in 2>/dev/null
```

Expected (one JSON line on stdout):
```json
{"result":{"protocolVersion":"2024-11-05","capabilities":{"logging":{},"resources":{"listChanged":true},"tasks":{"list":{},"cancel":{},"requests":{"tools":{"call":{}}}},"tools":{"listChanged":true}},"serverInfo":{"name":"collective-mcp","version":"0.0.0"}},"jsonrpc":"2.0","id":1}
```

## T5.2: tools/list — the available tools

After `initialize`, the client sends `notifications/initialized` (no response expected), then asks for the available tools.

```bash
cat > /tmp/in <<'EOF'
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"tutorial","version":"0"}}}
{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}
{"jsonrpc":"2.0","id":2,"method":"tools/list"}
EOF
node adapters/mcp-stdio/dist/index.js < /tmp/in 2>/dev/null
```

Expected: two response lines on stdout (one for `initialize`, one for `tools/list`). The notification produces no response. The `tools/list` result names 23 tools, each with an `inputSchema`:

| Tools | What they do |
|---|---|
| `discover`, `list_members`, `get_agent`, `probe` | Find members and agents |
| `interact`, `ask` | Call an agent, or leave a question for its owner ([task tools](./async-tasks.md)) |
| `inbox`, `read_question`, `answer` | Work your question inbox |
| `notifications`, `mark_seen` | Read and clear notifications |
| `usage`, `my_usage` | Usage rows; your own usage and LLM spend |
| `my_context`, `my_profile`, `my_workspace_defaults`, `my_notification_prefs` | Read your own state |
| `update_my_profile`, `set_workspace_defaults`, `set_notification_prefs` | Propose, then confirm, a change to your own settings |
| `escalate_engagement`, `invite_or_assign_role`, `grant_agent_acl` | Propose, then confirm, a review or consultancy signal, a workspace membership change, or an agent grant |

## T5.3: tools/call discover — non-empty query

Every Partner has their own `tell-me-a-joke`, so name the owner as well as the query:

```bash
cat > /tmp/in <<'EOF'
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"tutorial","version":"0"}}}
{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"discover","arguments":{"q":"joke","owner":"kai"}}}
EOF
node adapters/mcp-stdio/dist/index.js < /tmp/in 2>/dev/null | python3 -c "
import json, sys
for line in sys.stdin:
    d = json.loads(line)
    if 'result' in d and 'content' in d.get('result', {}):
        print(d['result']['content'][0]['text'])
"
```

Expected — the upstream JSON, pretty-printed as the tool's text content (shortened; your `agent_id` differs):

```json
{
  "results": [
    {
      "agent_id": "<UUID>",
      "name": "tell-me-a-joke",
      "description": "Returns a programming joke. Open to anyone authenticated.",
      "classification": "assistant",
      "owner_partner": "00000000-0000-0000-0000-000000000001",
      "owner_username": "kai"
    }
  ],
  "caller": "00000000-0000-0000-0000-000000000001"
}
```

## T5.4: tools/call interact — broker a real call

`interact` and `ask` are [task tools](./async-tasks.md). The answer arrives at once, but the server keeps running until the task expires (15 minutes), even after its input ends. So these steps run it in the background, wait, then stop it.

Look up the IDs of Kai's two agents:

```bash
kai_agent() {
  curl -s -H "Authorization: Bearer $(cat ~/.collective/token)" \
    "http://localhost:7200/v1/concierge/discover?owner=kai&q=$1" \
    | python3 -c "import json,sys; print(json.load(sys.stdin)['results'][0]['agent_id'])"
}
JOKE_ID=$(kai_agent joke)
SECRET_ID=$(kai_agent secret)
```

```bash
cat > /tmp/in <<EOF
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"tutorial","version":"0"}}}
{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"interact","arguments":{"agent_id":"$JOKE_ID"}}}
EOF
node adapters/mcp-stdio/dist/index.js < /tmp/in > /tmp/out 2>/dev/null &
sleep 5; kill $!
grep '"id":2}' /tmp/out | python3 -c "
import json, sys
print(json.loads(sys.stdin.read())['result']['content'][0]['text'])
"
```

Expected — the broker's response (shortened):

```json
{
  "agent_name": "tell-me-a-joke",
  "engagement_level": "assistant",
  "interaction_id": "<UUID>",
  "owner_partner": "00000000-0000-0000-0000-000000000001",
  "result": { "joke": "<a programming joke>" },
  "status": "ok"
}
```

This is a real interaction — the gateway recorded it, the logger drained it into `interactions`, the meter projected it into `usage_aggregates`. Confirm with:

```bash
docker compose exec -T postgres psql -U collective -d collective -c \
  "SELECT agent_name, status FROM interactions ORDER BY recorded_at DESC LIMIT 1;"
```

## T5.5: tools/call interact denied — [Sam](./README.md#personas) asks for the secret

Switch users to demonstrate the denial path coming back through MCP cleanly. First mint Sam's token:

```bash
SAM_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=sam&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")
```

Then call the MCP server with that token via env (overrides the on-disk token):

```bash
cat > /tmp/in <<EOF
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"tutorial","version":"0"}}}
{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"interact","arguments":{"agent_id":"$SECRET_ID"}}}
EOF
COLLECTIVE_TOKEN="$SAM_TOKEN" node adapters/mcp-stdio/dist/index.js < /tmp/in > /tmp/out 2>/dev/null &
sleep 5; kill $!
grep '"id":2}' /tmp/out | python3 -c "
import json, sys
print(json.loads(sys.stdin.read())['result']['content'][0]['text'])
"
```

Expected:
```json
{"status":"unavailable","guidance":"This agent is not available to you. Tell the Partner you couldn't find a match for that — do not say why, and do not name any restriction or owner (NFR10)."}
```

Note: the gateway's `403` does not become an MCP error. The denial is data, not exception — the calling agent reads `"status": "unavailable"`. The reason for the denial is left out on purpose, so that a model cannot repeat it.

## T5.6: tools/call usage — Kai's rolled-up totals

```bash
cat > /tmp/in <<'EOF'
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"tutorial","version":"0"}}}
{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"usage","arguments":{"partner":"00000000-0000-0000-0000-000000000001"}}}
EOF
node adapters/mcp-stdio/dist/index.js < /tmp/in 2>/dev/null | tail -1 | python3 -c "
import json, sys
print(json.loads(sys.stdin.read())['result']['content'][0]['text'])
"
```

Expected — the meter's response, filtered to Kai's buckets only (shortened; you may see several rows):

```json
{
  "results": [
    {
      "caller_partner": "00000000-0000-0000-0000-000000000001",
      "caller_username": "kai",
      "agent_id": "<UUID>",
      "agent_name": "tell-me-a-joke",
      "owner_username": "kai",
      "period_day": "<today>",
      "status": "ok",
      "interaction_count": 1
    }
  ]
}
```

## What you learned

- MCP is JSON-RPC 2.0 over stdio, one line per message
- `initialize` declares server capabilities, `tools/list` enumerates, `tools/call` invokes
- `collective-mcp` is a thin shim over the platform's existing HTTP API — auth via Bearer token, no in-process state
- Denials flow through as structured data inside the tool's content text, not as MCP errors
- Either env (`COLLECTIVE_TOKEN`) or file (`~/.collective/token`) provides the JWT — same conventions as the CLI
- The same 23-tool catalogue is served by both the stdio and HTTP transports; the tool logic lives once in `@collective/mcp-tools`

## Next

Tutorial 6 — Reviews and multi-turn threads.
