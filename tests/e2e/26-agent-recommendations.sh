#!/usr/bin/env bash
# 26 — Recommend existing agents (Phase 3 #7 — FR25, part 2).
#
# When a Partner has a recurring unmet pattern AND an existing agent (they
# haven't used) now matches it by keyword, /v1/suggestions points them at that
# agent (action=try_agent) instead of nudging them to build one.
#
# Seeds a recurring pattern for Sam that matches tell-me-a-joke's description
# ("Returns a programming joke"), after ensuring Sam is "unused" for it.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 26 — Recommend existing agents  ======================="

C0="0c000000-0000-0000-0000-000000000000"
SAM_ID="00000000-0000-0000-0000-000000000003"
JOKE_ID="10000000-0000-0000-0000-000000000001"   # tell-me-a-joke, desc: "Returns a programming joke…"
PATTERN="programming joke"                         # substring of the joke agent's description

SAM_TOKEN=$(acquire_token sam dev)

step "T26.0" "Sam acquires a token"
assert_nonempty "$SAM_TOKEN"

# Make Sam "unused" for the joke agent + seed a recurring matching pattern.
psql_exec -c "DELETE FROM interactions WHERE caller_partner = '$SAM_ID' AND agent_id = '$JOKE_ID';" >/dev/null
psql_exec -c "DELETE FROM demand_signals WHERE caller_partner = '$SAM_ID' AND query_text = '$PATTERN';" >/dev/null
psql_exec -c "
  INSERT INTO demand_signals (collective_id, outbox_id, caller_partner, query_text, signal_type, occurred_at)
  VALUES
    ('$C0', gen_random_uuid(), '$SAM_ID', '$PATTERN', 'probe-all-declined', now()),
    ('$C0', gen_random_uuid(), '$SAM_ID', '$PATTERN', 'probe-all-declined', now());" >/dev/null

step "T26.1" "Sam's suggestions include the recurring pattern"
SUG=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/suggestions")
FOUND=$(jpython "$SUG" "next((x for x in d['suggestions'] if x['pattern']==\"$PATTERN\"), None) is not None")
assert_eq "True" "$FOUND"

step "T26.2" "  …it recommends an existing agent (action=try_agent)"
assert_eq "try_agent" "$(jpython "$SUG" "next(x['action'] for x in d['suggestions'] if x['pattern']==\"$PATTERN\")")"

step "T26.3" "  …tell-me-a-joke is in matching_agents"
HAS_JOKE=$(jpython "$SUG" "any(a['name']=='tell-me-a-joke' for a in next(x for x in d['suggestions'] if x['pattern']==\"$PATTERN\").get('matching_agents',[]))")
assert_eq "True" "$HAS_JOKE"

step "T26.4" "  …the prompt names the agent to try"
NAMES_IT=$(jpython "$SUG" "'tell-me-a-joke' in next(x['prompt'] for x in d['suggestions'] if x['pattern']==\"$PATTERN\")")
assert_eq "True" "$NAMES_IT"

# Cleanup the seeded markers.
psql_exec -c "DELETE FROM demand_signals WHERE caller_partner = '$SAM_ID' AND query_text = '$PATTERN';" >/dev/null

print_summary
