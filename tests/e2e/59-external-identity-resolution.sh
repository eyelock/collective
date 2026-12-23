#!/usr/bin/env bash
# 59 — External identities resolve at read time (ADR-0135).
#
# An inbound Slack/GitHub message whose author maps to no member is stored with
# its raw handle (author_external) and, when it opens a thread, started_by_external
# (NOT a fallback to the forum owner — that was the "started_by lies" bug). This
# chapter proves the READ-TIME half: linking that handle to a member later
# re-attributes every past render, with no backfill, and unlinking reverts it —
# because resolution happens at read time, through one chokepoint, keyed
# (adapter, address) with the adapter derived from the scope's binding.
#
# Setup is store-level (the inbound webhook path is exercised in ch33); this
# chapter owns the read-time resolver + the started_by_external schema (ADR-0135).

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 59 — External identities resolve at read time ========"

GENERAL_FORUM="f0000000-0000-0000-0000-000000000001"
SAM_TOKEN=$(acquire_token sam dev)
KAI_TOKEN=$(acquire_token kai dev)

# A Slack user id unique to this run (Slack ids are workspace-local handles).
EXT="U59E2E$$"
DID=$(psql_exec -c "SELECT gen_random_uuid();" | xargs)
C0=$(psql_exec -c "SELECT collective_id FROM forums WHERE id='$GENERAL_FORUM';" | xargs)
assert_nonempty "$C0"

# Idempotency — clear any prior run's rows.
psql_exec -c "DELETE FROM discussion_bindings WHERE scope_id='$DID';" >/dev/null
psql_exec -c "DELETE FROM discussion_messages WHERE author_external='$EXT';" >/dev/null
psql_exec -c "DELETE FROM discussions WHERE started_by_external='$EXT';" >/dev/null
psql_exec -c "DELETE FROM identity_links WHERE adapter='slack' AND address='$EXT';" >/dev/null

# Seed: a thread opened by an unmapped Slack author, plus one external-authored
# message, plus the slack binding that names the scope's adapter (read-time
# resolution derives the adapter from here — it is NOT stored on the message).
psql_exec -c "INSERT INTO discussions (id, collective_id, forum_id, topic, started_by, started_by_external, started_by_external_adapter)
              VALUES ('$DID', '$C0', '$GENERAL_FORUM', 'e2e-c59 inbound thread', NULL, '$EXT', 'slack');" >/dev/null
psql_exec -c "INSERT INTO discussion_messages (id, collective_id, discussion_id, author_external, author_status, body, outbox_id)
              VALUES (gen_random_uuid(), '$C0', '$DID', '$EXT', 'unmapped', 'posted from slack', gen_random_uuid());" >/dev/null
psql_exec -c "INSERT INTO discussion_bindings (collective_id, scope_type, scope_id, adapter_type, external_ref)
              VALUES ('$C0', 'discussion', '$DID', 'slack', 'C59E2E');" >/dev/null

step "T59.1" "Unmapped: the thread renders the raw handle with a sourced badge, not the forum owner"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/discussions/$DID")
assert_eq "$EXT"  "$(jpath "$RESP" "['started_by_external']")"
assert_eq "Slack" "$(jpath "$RESP" "['started_by_source']")"
assert_eq ""      "$(jpath "$RESP" "['started_by_username']")"
assert_eq "$EXT"  "$(jpython "$RESP" "d['messages'][0]['author_external']")"
assert_eq "Slack" "$(jpython "$RESP" "d['messages'][0]['author_source']")"

step "T59.2" "Sam links that Slack identity to himself"
LRESP=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"adapter\":\"slack\",\"address\":\"$EXT\"}" \
  "$REGISTRY_URL/v1/partners/sam/identity-links")
LINK_ID=$(jpath "$LRESP" "['identity_id']")
assert_nonempty "$LINK_ID"

step "T59.3" "Retroactive: the SAME thread now reads as Sam — starter and message author — with the handle gone"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/discussions/$DID")
assert_eq "sam" "$(jpath "$RESP" "['started_by_username']")"
assert_eq ""    "$(jpython "$RESP" "d.get('started_by_external','')")"
assert_eq ""    "$(jpython "$RESP" "d.get('started_by_source','')")"
assert_eq "sam" "$(jpython "$RESP" "d['messages'][0]['author_username']")"
assert_eq ""    "$(jpython "$RESP" "d['messages'][0].get('author_external','')")"

step "T59.4" "Read-time, not a backfill: unlinking reverts the render to the external handle"
status=$(http_status -X DELETE -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/identity-links/$LINK_ID")
assert_eq "200" "$status"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/discussions/$DID")
assert_eq "$EXT" "$(jpath "$RESP" "['started_by_external']")"
assert_eq ""     "$(jpath "$RESP" "['started_by_username']")"

# Cleanup
psql_exec -c "DELETE FROM discussion_bindings WHERE scope_id='$DID';" >/dev/null
psql_exec -c "DELETE FROM discussion_messages WHERE discussion_id='$DID';" >/dev/null
psql_exec -c "DELETE FROM discussions WHERE id='$DID';" >/dev/null

# --- Outbound: one address, two integrations on the same workspace (ADR-0135 §4) -----
# A member with TWO Slack integrations bound to the same workspace links the SAME
# user id to BOTH — so the outbound mirror resolves their handle whichever
# integration a thread syncs through. Before the per-integration unique key the
# second link silently overwrote the first (one row, wrong integration_id).
EXT2="U59INT$$"
INTA="a59e2e00-0000-0000-0000-000000000001"
INTB="a59e2e00-0000-0000-0000-000000000002"
psql_exec -c "DELETE FROM identity_links WHERE address='$EXT2';" >/dev/null
psql_exec -c "DELETE FROM integrations WHERE id IN ('$INTA','$INTB');" >/dev/null
psql_exec -c "INSERT INTO integrations (id, collective_id, kind, enabled_spines, display_name, credentials_encrypted, credentials_iv, owner_scope)
              VALUES ('$INTA','$C0','slack','{discuss}','c59-slack-a','\\x00','\\x00','collective'),
                     ('$INTB','$C0','slack','{discuss}','c59-slack-b','\\x00','\\x00','collective');" >/dev/null

step "T59.5" "Same Slack id links to TWO integrations — both succeed, two rows persist"
RA=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"adapter\":\"slack\",\"address\":\"$EXT2\",\"integration_id\":\"$INTA\"}" \
  "$REGISTRY_URL/v1/partners/sam/identity-links")
assert_nonempty "$(jpath "$RA" "['identity_id']")"
RB=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"adapter\":\"slack\",\"address\":\"$EXT2\",\"integration_id\":\"$INTB\"}" \
  "$REGISTRY_URL/v1/partners/sam/identity-links")
assert_nonempty "$(jpath "$RB" "['identity_id']")"
assert_eq "2" "$(psql_exec -c "SELECT count(*) FROM identity_links WHERE address='$EXT2' AND recipient_id='$(psql_exec -c "SELECT id FROM partners WHERE username='sam';" | xargs)';" | xargs)"

step "T59.6" "Re-linking the same integration is idempotent — still two rows"
RA2=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"adapter\":\"slack\",\"address\":\"$EXT2\",\"integration_id\":\"$INTA\"}" \
  "$REGISTRY_URL/v1/partners/sam/identity-links")
assert_eq "$(jpath "$RA" "['identity_id']")" "$(jpath "$RA2" "['identity_id']")"
assert_eq "2" "$(psql_exec -c "SELECT count(*) FROM identity_links WHERE address='$EXT2';" | xargs)"

# Cleanup
psql_exec -c "DELETE FROM identity_links WHERE address='$EXT2';" >/dev/null
psql_exec -c "DELETE FROM integrations WHERE id IN ('$INTA','$INTB');" >/dev/null

print_summary
