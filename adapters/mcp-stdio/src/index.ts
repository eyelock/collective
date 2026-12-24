// collective-mcp stdio transport.
//
// Spawned as a child process by MCP clients (Claude Code, Cursor, TermQ).
// Reads a Bearer token from disk or env, then serves the full Collective
// tool catalogue over JSON-RPC/stdio.
//
// All tool logic lives in @collective/mcp-tools — this file is purely
// transport wiring and token acquisition.
//
// Configuration:
//   CONCIERGE_URL        http://localhost:7200   where to send tool calls
//   METER_URL            http://localhost:7300   usage tool only
//   COLLECTIVE_TOKEN     raw JWT, overrides the token file
//   COLLECTIVE_CONFIG_DIR  default ~/.collective

import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import { StdioServerTransport } from "@modelcontextprotocol/sdk/server/stdio.js";
import { InMemoryTaskMessageQueue } from "@modelcontextprotocol/sdk/experimental/tasks";
import { registerTools, registerResources } from "@collective/mcp-tools";
import { loadToken } from "./lib.js";
import { StdioTaskStore } from "./task_store.js";

// mcp-stdio runs OUTSIDE the service mesh (spawned on the partner's machine by
// Claude Code / Cursor / TermQ), so it reaches concierge/meter over the public
// ingress: prefer *_PUBLIC_URL, fall back to *_URL (ADR-0155). This is the
// opposite of the in-mesh collective-mcp adapter, which must use the internal
// *_URL (ADR-0113) — do not "unify" the two.
const CONCIERGE_URL =
  process.env.CONCIERGE_PUBLIC_URL ??
  process.env.CONCIERGE_URL ??
  "http://localhost:7200";
const METER_URL =
  process.env.METER_PUBLIC_URL ??
  process.env.METER_URL ??
  "http://localhost:7300";

async function main() {
  const token = await loadToken();
  if (!token) {
    process.stderr.write(
      "collective-mcp: no token — run `collective login` or set COLLECTIVE_TOKEN\n",
    );
    process.exit(1);
  }

  const server = new McpServer(
    { name: "collective-mcp", version: "0.0.0" },
    {
      capabilities: {
        logging: {},
        resources: {},
        tasks: {
          list: {},
          cancel: {},
          requests: { tools: { call: {} } },
        },
      },
      taskStore: new StdioTaskStore(),
      taskMessageQueue: new InMemoryTaskMessageQueue(),
    },
  );
  registerTools(server, token, CONCIERGE_URL, METER_URL);
  registerResources(server, token, CONCIERGE_URL);

  const transport = new StdioServerTransport();
  await server.connect(transport);

  process.stderr.write(
    `collective-mcp ready  concierge=${CONCIERGE_URL}  meter=${METER_URL}\n`,
  );
}

main().catch((err) => {
  process.stderr.write(`collective-mcp fatal: ${err}\n`);
  process.exit(1);
});
