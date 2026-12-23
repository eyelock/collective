#!/usr/bin/env bash
# 49 — Context directory (ADR-0096).
#
# The directory promotes the dashboard's "Open a context →" footer to a
# first-class surface: ONE filterable list of every openable context — members
# (Partner / Associate, ADR-0077) and live agents — built from the LIVE REGISTRY,
# never from interaction history. This chapter proves the two durable data-layer
# guarantees the web surface is assembled from:
#
#   A. Tier is the organising axis, and it comes from the registry's member data
#      (/v1/members carries `tier`): full members read 'partner', durable
#      associates read 'associate'. (ADR-0077 / ADR-0096 §2)
#   B. Only RESOLVABLE entities appear — the list is built from /v1/agents (which
#      excludes withdrawn agents by construction), so the deleted-counterparty
#      404 class dies by design: a seeded agent appears, and the moment it is
#      withdrawn it is gone from the source the directory reads. (ADR-0096 §3)
#
# The web rendering (filters-not-tabs, badges, no-UUIDs, owner_scope
# defensiveness) is covered by the services/web handler/template tests; this
# chapter owns the registry contract those reads depend on.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 49 — Context directory (ADR-0096)  ===================="

COLLECTIVE="c0"
C0="0c000000-0000-0000-0000-000000000000"
KAI_ID="00000000-0000-0000-0000-000000000001"
KAI_WS="1a000000-0000-0000-0000-000000000001"

# A throwaway agent we own (never one the other chapters depend on) — seeded,
# proven present, then withdrawn to prove the resolvable-only construction.
DIR_AGENT="49000000-0000-0000-0000-0000000a9e74"

KAI_TOKEN=$(acquire_token kai dev)
assert_nonempty "$KAI_TOKEN"

# Deterministic re-runs.
psql_exec -c "DELETE FROM agent_acls WHERE agent_id='$DIR_AGENT';
              DELETE FROM agents WHERE id='$DIR_AGENT';" >/dev/null 2>&1

step "T49.1" "Members carry a tier — full Partners read 'partner'"
# GET /v1/members is a bare array (ADR-0139), not a {members: [...]} envelope.
MEMBERS=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/members?collective_id=$COLLECTIVE")
KAI_TIER=$(jpython "$MEMBERS" "next((m.get('tier','') for m in d if m['username']=='kai'), 'MISSING')")
assert_eq "partner" "$KAI_TIER"

step "T49.2" "  …durable Associates read 'associate' (Alex, Sam's bookkeeper — ADR-0077)"
# Alex is Sam's associate — visible to Sam (introducer) not to Kai (ADR-0099 scoped visibility).
SAM_TOKEN=$(acquire_token sam dev)
SAM_MEMBERS=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/members?collective_id=$COLLECTIVE")
ALEX_TIER=$(jpython "$SAM_MEMBERS" "next((m.get('tier','') for m in d if m['username']=='alex'), 'MISSING')")
assert_eq "associate" "$ALEX_TIER"

step "T49.3" "  …every member row carries a tier (the directory's badge axis is never blank)"
NO_TIER=$(jpython "$MEMBERS" "sum(1 for m in d if not m.get('tier'))")
assert_eq "0" "$NO_TIER"

step "T49.4" "Seed a live agent → it appears in the agent source the directory reads"
psql_exec -c "
  INSERT INTO agents (id, collective_id, workspace_id, owner_partner, name, classification)
  VALUES ('$DIR_AGENT', '$C0', '$KAI_WS', '$KAI_ID', 'e2e-directory-probe', 'assistant');
  INSERT INTO agent_acls (collective_id, agent_id, subject, level)
  VALUES ('$C0', '$DIR_AGENT', 'open', 'full');" >/dev/null
AGENTS=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents?collective_id=$COLLECTIVE")
PRESENT=$(jpython "$AGENTS" "any(a['name']=='e2e-directory-probe' for a in d)")
assert_eq "True" "$PRESENT"

step "T49.5" "Withdraw it → it vanishes from the source (resolvable-only by construction)"
curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/agents/$DIR_AGENT/withdraw?collective_id=$COLLECTIVE&caller=$KAI_ID" >/dev/null
AGENTS_AFTER=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents?collective_id=$COLLECTIVE")
GONE=$(jpython "$AGENTS_AFTER" "any(a['name']=='e2e-directory-probe' for a in d)")
assert_eq "False" "$GONE"

step "T49.6" "  …so a name that no longer resolves is simply absent — the 404 class dies by design"
# /people/<handle> keeps its honest 404 for the stale direct link (NFR10); the
# directory just never OFFERS it, because it never reads history.
pass

# Cleanup — remove the throwaway agent entirely.
psql_exec -c "DELETE FROM agent_acls WHERE agent_id='$DIR_AGENT';
              DELETE FROM agents WHERE id='$DIR_AGENT';" >/dev/null

print_summary
