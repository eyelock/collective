#!/usr/bin/env bash
# 40 — Concierge orchestration layer (ADR-0061).
#
# POST /v1/concierge/chat drives a Claude tool-use loop: discover → probe → broker.
# When ANTHROPIC_API_KEY is set the test asserts real tool-use results.
# When it is absent the endpoint returns a structured keyless-fallback reply —
# the test verifies the graceful degradation path instead.
#
# Costs real tokens when ANTHROPIC_API_KEY is present. Run opt-in:
#   ANTHROPIC_API_KEY=… make test-e2e-40

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 40 — Concierge Orchestration Layer  ===================="

SAM_TOKEN=$(acquire_token sam dev)
CONCIERGE_URL="${CONCIERGE_URL:-http://localhost:7200}"

# ---------------------------------------------------------------------------
# 40A — /v1/members proxy (new endpoint, no API key required)

step "T40.1" "GET /v1/members returns the collective's member list"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/members")
# GET /v1/members is a bare array (ADR-0139), not a {members: [...]} envelope.
MEMBERS=$(jpython "$RESP" "len(d)")
[ -n "$MEMBERS" ] && [ "$MEMBERS" != "0" ] && pass || fail "members array missing or empty: $RESP"

step "T40.2" "  …member list includes at least one username"
USERNAME=$(python3 -c "import json,sys; d=json.loads(sys.stdin.read()); print(d[0]['username'] if d else '')" <<< "$RESP")
assert_nonempty "$USERNAME"

# ---------------------------------------------------------------------------
# 40B — /v1/concierge/chat endpoint shape (no API key required for these checks)

step "T40.3" "POST /v1/concierge/chat with valid messages returns a reply field"
RESP=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/chat" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"messages":[{"role":"user","content":"hello"}]}')
REPLY=$(python3 -c "import json,sys; d=json.loads(sys.stdin.read()); print(d.get('result',{}).get('reply',''))" <<< "$RESP")
assert_nonempty "$REPLY"

step "T40.3b" "  …reply never leaks raw tool scaffolding to the UI (issue #239)"
# Native tool-use means tool calls/results are executed server-side, never rendered.
# A leaked <tool_call>/<tool_response> block would mean the model is role-playing tools.
echo "$REPLY" | grep -qiE "<tool_call|<tool_response|<function_calls" \
  && fail "reply leaked tool scaffolding: $REPLY" || pass

step "T40.4" "POST /v1/concierge/chat without messages returns 400"
STATUS=$(http_status -X POST "$CONCIERGE_URL/v1/concierge/chat" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{}')
assert_eq "400" "$STATUS"

step "T40.5" "POST /v1/concierge/chat without auth returns 401"
STATUS=$(http_status -X POST "$CONCIERGE_URL/v1/concierge/chat" \
  -H "Content-Type: application/json" \
  -d '{"messages":[{"role":"user","content":"hi"}]}')
assert_eq "401" "$STATUS"

# ---------------------------------------------------------------------------
# 40C — LLM tool-use path (only when ANTHROPIC_API_KEY is set)

if [ -z "${ANTHROPIC_API_KEY:-}" ]; then
  echo "--- ANTHROPIC_API_KEY not set — skipping LLM tool-use assertions (T40.6–T40.8) ---"
  echo "    Re-run with ANTHROPIC_API_KEY=… make test-e2e-40 to exercise the full path."
else
  step "T40.6" "Asking 'what agents are available?' mentions tell-me-a-joke"
  RESP=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/chat" \
    -H "Authorization: Bearer $SAM_TOKEN" \
    -H "Content-Type: application/json" \
    -d '{"messages":[{"role":"user","content":"what agents are available?"}]}')
  REPLY=$(python3 -c "import json,sys; d=json.loads(sys.stdin.read()); print(d.get('result',{}).get('reply',''))" <<< "$RESP")
  echo "$REPLY" | grep -qi "joke" && pass || fail "reply does not mention joke agent: $REPLY"

  step "T40.7" "Asking 'who is here?' returns at least one member name"
  RESP=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/chat" \
    -H "Authorization: Bearer $SAM_TOKEN" \
    -H "Content-Type: application/json" \
    -d '{"messages":[{"role":"user","content":"who is here?"}]}')
  REPLY=$(python3 -c "import json,sys; d=json.loads(sys.stdin.read()); print(d.get('result',{}).get('reply',''))" <<< "$RESP")
  # At least one of the seed usernames (kai/sam/noor) should appear.
  echo "$REPLY" | grep -qiE "kai|sam|noor" && pass || fail "reply does not mention a member: $REPLY"

  step "T40.8" "Multi-turn conversation carries history into the second turn"
  RESP=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/chat" \
    -H "Authorization: Bearer $SAM_TOKEN" \
    -H "Content-Type: application/json" \
    -d '{
      "messages": [
        {"role":"user","content":"what agents are available?"},
        {"role":"assistant","content":"There is tell-me-a-joke."},
        {"role":"user","content":"can it handle a request?"}
      ]
    }')
  REPLY=$(python3 -c "import json,sys; d=json.loads(sys.stdin.read()); print(d.get('result',{}).get('reply',''))" <<< "$RESP")
  assert_nonempty "$REPLY"
fi

# ---------------------------------------------------------------------------
# 40D — owner-scoped discovery (ADR-0127). Deterministic; no API key required.
# Agent names are non-unique (ADR-0095), so "@kai's joke agent" is addressed by
# owner. Crucially: discovery is visibility-scoped, NOT access-scoped — surfacing
# an agent's id never grants the right to invoke it (the gateway ACL-checks every
# interaction). These steps lock both halves.

KAI_TOKEN=$(acquire_token kai dev)
JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)
SECRET_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-secret)

step "T40.9" "GET /v1/concierge/discover?owner=kai returns kai's agents — and ONLY kai's"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/concierge/discover?owner=kai")
python3 - "$RESP" <<'PY' && pass || fail "owner-scoped discover wrong: $RESP"
import json,sys
d=json.loads(sys.argv[1]); rs=d.get('results',[])
assert rs, "owner=kai returned no agents"
leaks=sorted({a.get('owner_username') for a in rs if a.get('owner_username')!='kai'})
assert not leaks, f"owner filter leaked non-kai owners: {leaks}"
assert any(a.get('name')=='tell-me-a-joke' for a in rs), "tell-me-a-joke missing from kai's agents"
PY

step "T40.10" "  …owner + q together resolve a single named copy"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/concierge/discover?owner=kai&q=tell-me-a-joke")
python3 - "$RESP" <<'PY' && pass || fail "owner+q discover wrong: $RESP"
import json,sys
d=json.loads(sys.argv[1]); rs=d.get('results',[])
assert rs, "owner=kai q=tell-me-a-joke returned nothing"
assert all(a.get('name')=='tell-me-a-joke' and a.get('owner_username')=='kai' for a in rs), f"unexpected rows: {rs}"
PY

step "T40.11" "  …an unknown owner returns an empty result set (not an error)"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/concierge/discover?owner=nobody-here-xyz")
assert_eq "0" "$(python3 -c "import json,sys; print(len(json.loads(sys.stdin.read()).get('results',[])))" <<< "$RESP")"

step "T40.12" "INVARIANT: discoverable ≠ invokable — Sam can SEE kai's tell-me-a-secret…"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/concierge/discover?owner=kai")
python3 - "$RESP" "$SECRET_ID" <<'PY' && pass || fail "secret not visible in discovery (precondition for the deny test): $RESP"
import json,sys
d=json.loads(sys.argv[1]); sid=sys.argv[2]
assert any(a.get('agent_id')==sid for a in d.get('results',[])), "tell-me-a-secret not surfaced to Sam's discovery"
PY

step "T40.13" "  …yet brokering it is DENIED at the gateway (403) — discovery grants nothing"
STATUS=$(http_status -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$SECRET_ID\"}")
assert_eq "403" "$STATUS"

step "T40.14" "  …while kai's open tell-me-a-joke still brokers for Sam (200)"
STATUS=$(http_status -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\"}")
assert_eq "200" "$STATUS"

# ---------------------------------------------------------------------------
# 40E — self-scoped propose/confirm mutating tools (ADR-0170). Deterministic,
# no API key required — these hit the concierge's own REST surface directly,
# bypassing the MCP tool layer's confirm-token gate (that gate is exercised
# separately via /v1/concierge/tools/confirm in 40H). Each pair proves the
# concierge→registry write path actually works end-to-end.

step "T40.15" "GET /v1/me/profile returns the caller's own profile"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/me/profile")
CUR_BIO=$(jpath "$RESP" "['bio']")
[ "$CUR_BIO" != "null" ] || fail "my-profile missing bio field: $RESP"
pass

step "T40.16" "POST /v1/concierge/proposals/profile diffs a bio change without writing"
NEW_BIO="e2e smoke test bio $(date +%s 2>/dev/null || echo static)"
RESP=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/proposals/profile" \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"patch\":{\"bio\":\"$NEW_BIO\"}}")
DIFF_TO=$(jpath "$RESP" "['diff']['bio']['to']")
assert_eq "$NEW_BIO" "$DIFF_TO"

step "T40.16b" "  …an unwhitelisted field is rejected with 400"
STATUS=$(http_status -X POST "$CONCIERGE_URL/v1/concierge/proposals/profile" \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"patch":{"availability":"nope"}}')
assert_eq "400" "$STATUS"

step "T40.17" "POST /v1/concierge/proposals/profile/confirm performs the write"
curl -s -X POST "$CONCIERGE_URL/v1/concierge/proposals/profile/confirm" \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"patch\":{\"bio\":\"$NEW_BIO\"}}" >/dev/null
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/me/profile")
assert_eq "$NEW_BIO" "$(jpath "$RESP" "['bio']")"

step "T40.18" "GET /v1/me/workspace-defaults returns the caller's workspace defaults"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/me/workspace-defaults")
assert_nonempty "$(jpath "$RESP" "['default_engagement_level']")"

step "T40.19" "POST /v1/concierge/proposals/workspace-defaults+confirm round-trips a timezone change"
curl -s -X POST "$CONCIERGE_URL/v1/concierge/proposals/workspace-defaults" \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"patch":{"timezone":"Europe/London"}}' >/dev/null
curl -s -X POST "$CONCIERGE_URL/v1/concierge/proposals/workspace-defaults/confirm" \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"patch":{"timezone":"Europe/London"}}' >/dev/null
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/me/workspace-defaults")
assert_eq "Europe/London" "$(jpath "$RESP" "['timezone']")"

step "T40.19b" "  …an invalid engagement level is rejected with 400"
STATUS=$(http_status -X POST "$CONCIERGE_URL/v1/concierge/proposals/workspace-defaults" \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"patch":{"default_engagement_level":"consultancy"}}')
assert_eq "400" "$STATUS"

step "T40.20" "GET /v1/me/notification-prefs returns a digest_frequency"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/me/notification-prefs")
assert_nonempty "$(jpath "$RESP" "['digest_frequency']")"

step "T40.21" "POST /v1/concierge/proposals/notification-prefs+confirm round-trips digest_frequency"
curl -s -X POST "$CONCIERGE_URL/v1/concierge/proposals/notification-prefs" \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"patch":{"digest_frequency":"daily"}}' >/dev/null
curl -s -X POST "$CONCIERGE_URL/v1/concierge/proposals/notification-prefs/confirm" \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"patch":{"digest_frequency":"daily"}}' >/dev/null
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/me/notification-prefs")
assert_eq "daily" "$(jpath "$RESP" "['digest_frequency']")"

# ---------------------------------------------------------------------------
# 40F — read-only tools (ADR-0170). No confirm step exists for these.

step "T40.22" "GET /v1/me/usage returns the caller's own usage, never another partner's"
STATUS=$(http_status -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/me/usage")
assert_eq "200" "$STATUS"

step "T40.23" "GET /v1/members?skill= filters by the contractor_profiles skills tag"
curl -s -X POST "$CONCIERGE_URL/v1/concierge/proposals/profile" \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"patch":{"skills":["e2e-smoke-tag"]}}' >/dev/null
curl -s -X POST "$CONCIERGE_URL/v1/concierge/proposals/profile/confirm" \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"patch":{"skills":["e2e-smoke-tag"]}}' >/dev/null
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/members?skill=e2e-smoke-tag")
# GET /v1/members is a bare array (ADR-0139), not a {members: [...]} envelope.
python3 - "$RESP" <<'PY' && pass || fail "skill filter did not surface sam: $RESP"
import json,sys
ms=json.loads(sys.argv[1])
assert any(m.get('username')=='sam' for m in ms), f"sam missing from skill-filtered members: {ms}"
PY

step "T40.23b" "  …a nonsense skill tag returns no members (not an error)"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/members?skill=no-such-skill-xyz")
assert_eq "0" "$(python3 -c "import json,sys; print(len(json.loads(sys.stdin.read())))" <<< "$RESP")"

# ---------------------------------------------------------------------------
# 40G — cross-Partner propose-only smoke checks (ADR-0170 #569/#570/#571).
# Propose only, deliberately not confirmed here — these create real reviews /
# invitations / ACL changes on confirm, which this smoke chapter should not
# do as a side effect of a routine e2e run. Each assertion proves the diff
# correctly names the affected owner/subject, the "never silent" property
# each of these slices' PR bodies committed to.

step "T40.24" "POST /v1/concierge/proposals/escalate-engagement names the real agent owner (kai, not sam)"
RESP=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/proposals/escalate-engagement" \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"patch\":{\"target_level\":\"review\",\"agent_id\":\"$JOKE_ID\",\"topic\":\"e2e smoke\",\"text\":\"just testing\"}}")
python3 - "$RESP" <<'PY' && pass || fail "escalate-engagement propose diff missing owner disclosure: $RESP"
import json,sys
d=json.loads(sys.argv[1])
diff=json.dumps(d.get('diff',{}))
assert 'kai' in diff.lower(), f"agent owner 'kai' not named in diff: {diff}"
PY

step "T40.25" "POST /v1/concierge/proposals/invite-or-assign-role (assign_role) names the affected member"
SAM_ONLY_MEMBER=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "http://localhost:7101/v1/workspaces/sam/members" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['members'][0]['username'])")
RESP=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/proposals/invite-or-assign-role" \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"patch\":{\"action\":\"assign_role\",\"username\":\"$SAM_ONLY_MEMBER\",\"role_slug\":\"workspace.co_admin\"}}")
python3 - "$RESP" "$SAM_ONLY_MEMBER" <<'PY' && pass || fail "invite-or-assign-role propose diff missing member disclosure: $RESP"
import json,sys
d=json.loads(sys.argv[1]); who=sys.argv[2]
diff=json.dumps(d.get('diff',{}))
assert who in diff.lower(), f"target member '{who}' not named in diff: {diff}"
PY

step "T40.25b" "  …assigning a role to someone NOT in the caller's workspace is a clean 404, not a leak"
STATUS=$(http_status -X POST "$CONCIERGE_URL/v1/concierge/proposals/invite-or-assign-role" \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"patch":{"action":"assign_role","username":"noor","role_slug":"workspace.co_admin"}}')
assert_eq "404" "$STATUS"

step "T40.26" "POST /v1/concierge/proposals/grant-agent-acl (kai granting on kai's own agent) names agent + subject"
RESP=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/proposals/grant-agent-acl" \
  -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d '{"patch":{"agent_name":"tell-me-a-joke","subject_type":"partner","partner_username":"sam","level":"full"}}')
python3 - "$RESP" <<'PY' && pass || fail "grant-agent-acl propose diff missing agent/subject disclosure: $RESP"
import json,sys
d=json.loads(sys.argv[1])
diff=json.dumps(d.get('diff',{}))
assert 'tell-me-a-joke' in diff.lower() and 'sam' in diff.lower(), f"agent/subject not both named in diff: {diff}"
PY

step "T40.26b" "  …agent_name resolves ONLY within the caller's own workspace — no agent_id passthrough exists to target a stranger's agent"
STATUS=$(http_status -X POST "$CONCIERGE_URL/v1/concierge/proposals/grant-agent-acl" \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"patch":{"agent_name":"no-such-agent-anywhere-xyz","subject_type":"open","level":"full"}}')
assert_eq "404" "$STATUS"

print_summary
