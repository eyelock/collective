#!/usr/bin/env bash
# 79 — Run evals from a CI job and from a coding agent (ADR-0198, #40).
#
# The path of docs/tutorial/run-evals-from-ci-and-a-coding-agent.md: a CI job
# runs a skill's evals with an evals:run token through the CLI, a coding agent
# fixes the draft over MCP (adapters/mcp-stdio, as its member), and the job
# runs again. The web steps of the tutorial are API calls here.
#
# Whether a case passes needs a real model, so those steps are skipped when
# ANTHROPIC_API_KEY is not set (CI). A throwaway collective key then lets the
# estimate and the start work, and the runs end without an answer.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"
ROOT=$(cd "$HERE/../.." && pwd)

echo "=== Tutorial 79 — Evals from a CI job and a coding agent (ADR-0198) ="

KAI_TOKEN=$(acquire_token kai dev)
PLUGIN_NAME="e2e-evals-ci"
WORK=$(mktemp -d)

cleanup() {
  eval_dummy_key_drop
  psql_exec -c "DELETE FROM partner_tokens WHERE name='e2e-evci-job';
    DELETE FROM skills WHERE name='e2e-evci-sign-off';
    DELETE FROM plugins WHERE name='$PLUGIN_NAME';" >/dev/null 2>&1
}
cleanup
trap 'cleanup; rm -rf "$WORK"' EXIT

api() { # method url [body]
  curl -s -X "$1" "$2" -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" ${3:+-d "$3"}
}

eval_dummy_key "$KAI_TOKEN"

step "T79.1" "A skill with one test case"
PLUGIN_ID=$(jpath "$(api POST "$REGISTRY_URL/v1/workspaces/kai/plugins?collective_id=c0" \
  "{\"name\":\"$PLUGIN_NAME\",\"description\":\"evals from CI\"}")" "['id']")
SKILL_ID=$(jpath "$(api POST "$REGISTRY_URL/v1/plugins/$PLUGIN_ID/skills?collective_id=c0" \
  '{"name":"e2e-evci-sign-off","body":"Greet the person warmly.","frontmatter":{"name":"e2e-evci-sign-off","description":"How to greet a person. Use when someone says hello."}}')" "['id']")
api PUT "$GATEWAY_URL/v1/skills/$SKILL_ID/evals" \
  '{"evals":{"evals":[{"id":1,"prompt":"Say hello to me.","checks":[{"type":"contains","claim":"Have a good day"}]}]}}' >/dev/null
assert_nonempty "$SKILL_ID"

step "T79.2" "A token for the job, and the collective command"
EXPIRES=$(python3 -c "import datetime as d; print((d.datetime.now(d.timezone.utc)+d.timedelta(days=30)).strftime('%Y-%m-%dT%H:%M:%SZ'))")
MADE=$(api POST "$REGISTRY_URL/v1/workspaces/kai/tokens?collective_id=c0" \
  "{\"name\":\"e2e-evci-job\",\"scope\":\"evals:run\",\"expires_at\":\"$EXPIRES\"}")
EVT=$(jpath "$MADE" "['token']")
EVT_ID=$(jpath "$MADE" "['id']")
if [ -n "$EVT" ] && (cd "$ROOT/clients/cli" && go build -o "$WORK/collective" .); then pass; else fail "no token or no binary"; fi

# job runs the CLI as a CI job does: no terminal, no saved sign-in.
job() { # args… → output, then the exit code on the last line
  env -i PATH="$PATH" HOME="$WORK" GATEWAY_URL="$GATEWAY_URL" COLLECTIVE_TOKEN="$EVT" \
    "$WORK/collective" eval "$@" </dev/null 2>&1
  echo "$?"
}
code_of() { printf '%s' "$1" | tail -n1; }
runs() { psql_count "skill_evals WHERE skill_id='$SKILL_ID'"; }

step "T79.3" "With no maximum cost the job starts nothing and exits 2"
OUT=$(job run -skill "$SKILL_ID")
assert_eq "2 0" "$(code_of "$OUT") $(runs)"

step "T79.4" "Over its maximum it starts nothing and exits 1"
OUT=$(job run -skill "$SKILL_ID" -max-cost 0)
assert_eq "1 0" "$(code_of "$OUT") $(runs)"

step "T79.5" "Within it the job starts the run and waits for it to finish"
OUT=$(job run -skill "$SKILL_ID" -max-cost 1 -timeout 5m)
assert_eq "1" "$(runs)"
FIRST_RUN=$(printf '%s' "$OUT" | sed -n 's/^Run \([0-9a-f-]*\) started$/\1/p')
step "T79.6" "A case that fails makes the job exit 3"
if [ -n "${ANTHROPIC_API_KEY:-}" ]; then assert_eq "3" "$(code_of "$OUT")"; else skip "no model key"; fi

# ---- The coding agent, over MCP ----------------------------------------------
(cd "$ROOT" && pnpm --filter @collective/mcp-tools run build >/dev/null)

# tool <name> <json arguments> → the tool's answer as JSON. Each call starts the
# adapter, so a two-call tool goes through agent_session below.
cat >"$WORK/agent.mjs" <<'JS'
import { createRequire } from "node:module";
const require = createRequire(process.env.ADAPTER + "/package.json");
const { Client } = require("@modelcontextprotocol/sdk/client/index.js");
const { StdioClientTransport } = require("@modelcontextprotocol/sdk/client/stdio.js");
const client = new Client({ name: "e2e", version: "0" });
await client.connect(new StdioClientTransport({
  command: process.env.ADAPTER + "/node_modules/.bin/tsx",
  args: [process.env.ADAPTER + "/src/index.ts"],
  env: { ...process.env },
}));
const call = async (name, args) =>
  JSON.parse((await client.callTool({ name, arguments: args })).content[0].text);
const id = process.env.SKILL_ID;
const out = {};
out.suite = (await call("list_eval_suites", { limit: 100 })).suites.find((s) => s.id === id);
out.newest = await call("get_eval_run", { kind: "skill", id });
const draft = await call("get_skill_draft", { skill_id: id });
const save = await call("save_skill_draft", { patch: {
  skill_id: id, revision: draft.revision,
  body: "Greet the person warmly, then end your reply with: Have a good day",
} });
out.unsaved = (await call("get_skill_draft", { skill_id: id })).revision === draft.revision;
out.saved = await call("save_skill_draft", { confirm_token: save.confirm_token });
const run = await call("run_evals", { patch: { kind: "skill", id } });
out.proposed = Object.keys(run.diff);
out.started = await call("run_evals", { confirm_token: run.confirm_token });
console.log(JSON.stringify(out));
await client.close();
JS
AGENT=$(ADAPTER="$ROOT/adapters/mcp-stdio" SKILL_ID="$SKILL_ID" CONCIERGE_URL="$CONCIERGE_URL" \
  COLLECTIVE_TOKEN="$(acquire_token kai dev)" node "$WORK/agent.mjs")

step "T79.7" "The agent finds the suite with the job's run, and reads it without its id"
assert_eq "$FIRST_RUN $FIRST_RUN" "$(jpath "$AGENT" "['suite']['last_run']['run_id']") $(jpath "$AGENT" "['newest']['run_id']")"
step "T79.8" "The first save call changes nothing and the second saves the draft"
assert_eq "True ok" "$(jpath "$AGENT" "['unsaved']") $(jpath "$AGENT" "['saved']['status']")"
step "T79.9" "The agent sees the estimate, then starts one run"
assert_eq "True 2" "$(jpython "$AGENT" "'estimate' in d['proposed']") $(runs)"

step "T79.10" "An evals token is no sign-in for the agent"
assert_eq "401" "$(http_status "$CONCIERGE_URL/v1/concierge/evals/suites" -H "Authorization: Bearer $EVT")"

# Let the agent's run end, so the job's next one is the only one going.
SECOND_RUN=$(jpath "$AGENT" "['started']['run_id']")
for _ in $(seq 1 150); do
  STATUS=$(jpath "$(api GET "$GATEWAY_URL/v1/skills/$SKILL_ID/evals/runs/$SECOND_RUN")" "['status']")
  case "$STATUS" in passed | failed | error) break ;; esac
  sleep 2
done

step "T79.11" "The job passes on the saved draft"
OUT=$(job run -skill "$SKILL_ID" -max-cost 1 -timeout 5m)
if [ -n "${ANTHROPIC_API_KEY:-}" ]; then assert_eq "0" "$(code_of "$OUT")"; else skip "no model key"; fi

step "T79.12" "A revoked token is refused and starts nothing"
BEFORE=$(runs)
api DELETE "$REGISTRY_URL/v1/workspaces/kai/tokens/$EVT_ID?collective_id=c0" >/dev/null
OUT=$(job run -skill "$SKILL_ID" -max-cost 1)
assert_eq "1 $BEFORE" "$(code_of "$OUT") $(runs)"

print_summary
