#!/usr/bin/env bash
# node-dist-smoke — run the tsc-BUILT output of the Node packages we ship
# (#887). Unit tests (vitest/esbuild) and the e2e suite's Concierge (tsx)
# both run TypeScript source, so without this nothing exercises the dist/
# JavaScript the images actually start. A compiler change (e.g. TypeScript 7,
# #888) could alter what ships with every other check still green.
#
# Covers the two MCP adapters, which no e2e chapter starts. The Concierge's
# dist/ is exercised by the e2e job itself (ci.yml starts `node dist/index.js`).
# Needs no services: collective-mcp serves /health without its database, and
# mcp-stdio answers the MCP handshake + tools/list without calling a backend,
# and its task tools are run against a stub backend inside the check.
set -euo pipefail
cd "$(dirname "$0")/.."

echo "→ building @collective/mcp-tools, collective-mcp, mcp-stdio (tsc)"
pnpm --filter @collective/mcp-tools run build >/dev/null
pnpm --filter @collective/collective-mcp run build >/dev/null
pnpm --filter @collective/mcp-stdio run build >/dev/null

# --- collective-mcp: the HTTP MCP server image runs `node dist/index.js` -----
PORT=$(node -e 'const s=require("net").createServer().listen(0,()=>{console.log(s.address().port);s.close()})')
LOG=$(mktemp)
(cd adapters/collective-mcp && COLLECTIVE_MCP_PORT="$PORT" \
  DATABASE_URL="postgres://smoke:smoke@127.0.0.1:1/none?sslmode=disable" \
  exec node dist/index.js) >"$LOG" 2>&1 &
MCP_PID=$!
disown "$MCP_PID"  # no "Terminated" job notice when the trap kills it
trap 'kill "$MCP_PID" 2>/dev/null || true; rm -f "$LOG"' EXIT
ok=0
for _ in $(seq 1 30); do
  if [ "$(curl -s -o /dev/null -w '%{http_code}' "http://127.0.0.1:$PORT/health")" = "200" ]; then ok=1; break; fi
  kill -0 "$MCP_PID" 2>/dev/null || break
  sleep 0.5
done
if [ "$ok" != 1 ]; then
  echo "✗ collective-mcp dist/index.js did not serve /health"; cat "$LOG"; exit 1
fi
echo "✓ collective-mcp dist/index.js serves /health"

# --- mcp-stdio: the shipped CLI (dist/collective-mcp, shebang'd) -------------
COLLECTIVE_TOKEN=smoke CONCIERGE_URL=http://127.0.0.1:1 METER_URL=http://127.0.0.1:1 \
node - adapters/mcp-stdio/dist/collective-mcp <<'JS'
const { spawn } = require("child_process");
const cli = spawn(process.argv[2], [], { env: process.env, stdio: ["pipe", "pipe", "inherit"] });
const send = (m) => cli.stdin.write(JSON.stringify(m) + "\n");
let buf = "";
const fail = (msg) => { console.error("✗ mcp-stdio: " + msg); cli.kill(); process.exit(1); };
const timer = setTimeout(() => fail("no tools/list reply within 15s"), 15000);
cli.on("exit", (code) => fail(`exited early (code ${code})`));
cli.stdout.on("data", (chunk) => {
  buf += chunk;
  let nl;
  while ((nl = buf.indexOf("\n")) >= 0) {
    const line = buf.slice(0, nl); buf = buf.slice(nl + 1);
    if (!line.trim()) continue;
    const msg = JSON.parse(line);
    if (msg.id === 1) {
      send({ jsonrpc: "2.0", method: "notifications/initialized" });
      send({ jsonrpc: "2.0", id: 2, method: "tools/list" });
    } else if (msg.id === 2) {
      const names = (msg.result?.tools ?? []).map((t) => t.name);
      if (!names.includes("interact")) fail(`tools/list lacks "interact" (got ${names.length}: ${names.slice(0, 5).join(", ")}…)`);
      console.log(`✓ mcp-stdio dist/collective-mcp answers initialize + tools/list (${names.length} tools)`);
      clearTimeout(timer); cli.removeAllListeners("exit"); cli.kill(); process.exit(0);
    }
  }
});
send({ jsonrpc: "2.0", id: 1, method: "initialize",
  params: { protocolVersion: "2025-06-18", capabilities: {}, clientInfo: { name: "node-dist-smoke", version: "0" } } });
JS

# --- mcp-stdio: exits when its input ends, after task tools too (#171) -------
# The stub answers slowly, so input has ended while both answers are still
# being worked out: they must be written, and then the process must exit.
COLLECTIVE_TOKEN=smoke node - adapters/mcp-stdio/dist/collective-mcp <<'JS'
const { spawn } = require("child_process");
const http = require("http");
const fail = (msg) => { console.error("✗ mcp-stdio: " + msg); process.exit(1); };
const stub = http.createServer((req, res) => setTimeout(() => {
  res.setHeader("content-type", "application/json");
  res.end('{"status":"ok"}');
}, 1000));
stub.listen(0, "127.0.0.1", () => {
  const url = `http://127.0.0.1:${stub.address().port}`;
  const env = { ...process.env, CONCIERGE_URL: url, CONCIERGE_PUBLIC_URL: url };
  const cli = spawn(process.argv[2], [], { env, stdio: ["pipe", "pipe", "inherit"] });
  let out = "";
  cli.stdout.on("data", (chunk) => (out += chunk));
  const timer = setTimeout(() => { cli.kill(); fail("still running 15s after its input ended"); }, 15000);
  cli.on("close", (code) => {
    clearTimeout(timer);
    if (code !== 0) fail(`exit code ${code}`);
    const replies = out.split("\n").filter((l) => l.trim()).map((l) => JSON.parse(l));
    for (const id of [2, 3]) {
      const text = replies.find((m) => m.id === id)?.result?.content?.[0]?.text ?? "";
      if (!text.includes('"ok"')) fail(`no answer to request ${id} before exiting`);
    }
    console.log("✓ mcp-stdio dist/collective-mcp answers interact + ask, then exits when its input ends");
    stub.closeAllConnections();
    stub.close();
  });
  const call = (id, name, args) => ({ jsonrpc: "2.0", id, method: "tools/call", params: { name, arguments: args } });
  cli.stdin.end([
    { jsonrpc: "2.0", id: 1, method: "initialize",
      params: { protocolVersion: "2025-06-18", capabilities: {}, clientInfo: { name: "node-dist-smoke", version: "0" } } },
    { jsonrpc: "2.0", method: "notifications/initialized" },
    call(2, "interact", { agent_id: "a" }),
    call(3, "ask", { agent_id: "a", question: "q" }),
  ].map((m) => JSON.stringify(m) + "\n").join(""));
});
JS
