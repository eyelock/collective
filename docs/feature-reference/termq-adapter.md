# Tutorial 5: The MCP Stdio Server (collective-mcp)

`collective-mcp` is a TypeScript MCP server that exposes the Collective platform to any MCP-aware client — Claude Code, Cursor, TermQ, or any tool that can spawn a child process and speak JSON-RPC 2.0 over stdio. This tutorial walks through driving it by hand with JSON-RPC lines on stdin.

The tool catalogue (12 tools) lives in `@collective/mcp-tools` and is shared with the HTTP transport (`adapters/collective-mcp`). If you are wiring an HTTP client instead of a stdio one, substitute the HTTP endpoints from Tutorial 41 — the tools and their arguments are identical.

## Setup

Full stack as in Tutorials 1–3, plus a fresh [Kai](./README.md#personas) token cached on disk:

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
{"jsonrpc":"2.0","id":1,"result":{"capabilities":{"tools":{}},"protocolVersion":"2024-11-05","serverInfo":{"name":"collective-mcp","version":"0.0.0"}}}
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

Expected: two response lines on stdout (one for `initialize`, one for `tools/list`). The notification produces no response. The `tools/list` result names all twelve tools — `discover`, `list_members`, `get_agent`, `probe`, `interact`, `ask`, `usage`, `inbox`, `read_question`, `answer`, `notifications`, `mark_seen` — each with an `inputSchema`. They mirror the HTTP surfaces from Tutorials 1–8.

## T5.3: tools/call discover — non-empty query

```bash
cat > /tmp/in <<'EOF'
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"tutorial","version":"0"}}}
{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"discover","arguments":{"q":"joke"}}}
EOF
node adapters/mcp-stdio/dist/index.js < /tmp/in 2>/dev/null | python3 -c "
import json, sys
for line in sys.stdin:
    d = json.loads(line)
    if 'result' in d and 'content' in d.get('result', {}):
        print(d['result']['content'][0]['text'])
"
```

Expected — the upstream JSON, pretty-printed as the tool's text content:

```json
{
  "caller": "00000000-0000-0000-0000-000000000001",
  "query": "joke",
  "results": [
    {
      "agent_id": "10000000-0000-0000-0000-000000000001",
      "classification": "assistant",
      "description": "Returns a programming joke. Open to anyone authenticated.",
      "name": "tell-me-a-joke",
      "owner_partner": "00000000-0000-0000-0000-000000000001",
      "owner_username": "kai"
    }
  ]
}
```

## T5.4: tools/call interact — broker a real call

```bash
cat > /tmp/in <<'EOF'
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"tutorial","version":"0"}}}
{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"interact","arguments":{"agent_id":"10000000-0000-0000-0000-000000000001"}}}
EOF
node adapters/mcp-stdio/dist/index.js < /tmp/in 2>/dev/null | tail -1 | python3 -c "
import json, sys
print(json.loads(sys.stdin.read())['result']['content'][0]['text'])
"
```

Expected — the broker's response:

```json
{
  "agent_name": "tell-me-a-joke",
  "engagement_level": "assistant",
  "interaction_id": "<UUID>",
  "owner_partner": "00000000-0000-0000-0000-000000000001",
  "result": { "joke": "Why do programmers prefer dark mode? Because light attracts bugs." },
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
cat > /tmp/in <<'EOF'
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"tutorial","version":"0"}}}
{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"interact","arguments":{"agent_id":"10000000-0000-0000-0000-000000000002"}}}
EOF
COLLECTIVE_TOKEN="$SAM_TOKEN" node adapters/mcp-stdio/dist/index.js < /tmp/in 2>/dev/null | tail -1 | python3 -c "
import json, sys
print(json.loads(sys.stdin.read())['result']['content'][0]['text'])
"
```

Expected:
```json
{
  "agent_name": "tell-me-a-secret",
  "reason": "open deny",
  "status": "denied"
}
```

Note: the gateway's `403` does not become an MCP error. The denial is data, not exception — the calling agent reads `"status": "denied"` and decides what to do.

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

Expected — the meter's response, filtered to Kai's buckets only:

```json
{
  "results": [
    {
      "agent_name": "tell-me-a-joke",
      "agent_id": "10000000-…0001",
      "caller_partner": "00000000-…0001",
      "caller_username": "kai",
      "interaction_count": N,
      "period_day": "2026-05-26",
      "status": "ok"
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
- The same 12-tool catalogue is served by both the stdio and HTTP transports; the tool logic lives once in `@collective/mcp-tools`

## Next

Tutorial 6 — Reviews and multi-turn threads.
