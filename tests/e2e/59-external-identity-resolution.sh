#!/usr/bin/env bash
# 59 — External identities resolve at read time (ADR-0135).
#
# An inbound Slack/GitHub message whose author maps to no member is stored with
# its raw handle (author_external) and, when it opens a thread, started_by_external
# (NOT a fallback to the forum owner — that was the "started_by lies" bug). This
# chapter proves the READ-TIME half: once a member proves that handle is theirs,
# every past render is credited to them, with no backfill, because resolution
# happens at read time, through one chokepoint, keyed on the integration the row
# arrived through and the address. A link alone credits nobody, and removing a
# proven link leaves what it already credited.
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
psql_exec -c "DELETE FROM external_identities WHERE adapter='slack' AND address='$EXT';" >/dev/null
INT="a59e2e00-0000-0000-0000-000000000000"
psql_exec -c "DELETE FROM integrations WHERE id='$INT';" >/dev/null
psql_exec -c "INSERT INTO integrations (id, collective_id, kind, enabled_spines, display_name, credentials_encrypted, credentials_iv, owner_scope)
              VALUES ('$INT','$C0','slack','{discuss}','c59-slack','\\x00','\\x00','collective');" >/dev/null

# Seed: a thread opened by an unmapped Slack author, plus one external-authored
# message, each recording the integration it arrived through, plus the slack
# binding that names the badge of a still-unmapped author.
psql_exec -c "INSERT INTO discussions (id, collective_id, forum_id, topic, started_by, started_by_external, started_by_external_adapter, inbound_integration_id)
              VALUES ('$DID', '$C0', '$GENERAL_FORUM', 'e2e-c59 inbound thread', NULL, '$EXT', 'slack', '$INT');" >/dev/null
psql_exec -c "INSERT INTO discussion_messages (id, collective_id, discussion_id, author_external, author_status, body, outbox_id, inbound_integration_id)
              VALUES (gen_random_uuid(), '$C0', '$DID', '$EXT', 'unmapped', 'posted from slack', gen_random_uuid(), '$INT');" >/dev/null
psql_exec -c "INSERT INTO discussion_bindings (collective_id, scope_type, scope_id, adapter_type, external_ref)
              VALUES ('$C0', 'discussion', '$DID', 'slack', 'C59E2E');" >/dev/null

step "T59.1" "Unmapped: the thread renders the raw handle with a sourced badge, not the forum owner"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/discussions/$DID")
assert_eq "$EXT"  "$(jpath "$RESP" "['started_by_external']")"
assert_eq "Slack" "$(jpath "$RESP" "['started_by_source']")"
assert_eq ""      "$(jpath "$RESP" "['started_by_username']")"
assert_eq "$EXT"  "$(jpython "$RESP" "d['messages'][0]['author_external']")"
assert_eq "Slack" "$(jpython "$RESP" "d['messages'][0]['author_source']")"

# link <token> <user> <address> <integration> makes a Slack link.
link() {
  curl -s -X POST -H "Authorization: Bearer $1" -H 'Content-Type: application/json' \
    -d "{\"adapter\":\"slack\",\"address\":\"$3\",\"integration_id\":\"$4\"}" \
    "$REGISTRY_URL/v1/partners/$2/identity-links"
}

step "T59.2" "Sam links that Slack identity to himself, in the integration it belongs to"
assert_eq "400" "$(http_status -X POST -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"adapter\":\"slack\",\"address\":\"$EXT\"}" "$REGISTRY_URL/v1/partners/sam/identity-links")"
assert_nonempty "$(jpath "$(link "$SAM_TOKEN" sam "$EXT" "$INT")" "['identity_id']")"
step "T59.2b" "  …a link alone credits nobody"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/discussions/$DID")
assert_eq "$EXT|" "$(jpython "$RESP" "d.get('started_by_external','')+'|'+d.get('started_by_username','')")"
prove_handle sam slack "$EXT" "$INT"

step "T59.3" "Retroactive: the SAME thread now reads as Sam — starter and message author — with the handle gone"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/discussions/$DID")
assert_eq "sam" "$(jpath "$RESP" "['started_by_username']")"
assert_eq ""    "$(jpython "$RESP" "d.get('started_by_external','')")"
assert_eq ""    "$(jpython "$RESP" "d.get('started_by_source','')")"
assert_eq "sam" "$(jpython "$RESP" "d['messages'][0]['author_username']")"
assert_eq ""    "$(jpython "$RESP" "d['messages'][0].get('author_external','')")"

step "T59.4" "Read-time, not a backfill: the stored rows still name only the handle"
assert_eq "0" "$(psql_count "discussion_messages WHERE discussion_id='$DID' AND author_partner IS NOT NULL")"
assert_eq "0" "$(psql_count "discussions WHERE id='$DID' AND started_by IS NOT NULL")"

step "T59.4b" "Sam removes the proven link: what it credited stays his"
LIST=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/partners/sam/identity-links")
PROVEN_ID=$(jpython "$LIST" "next((i['identity_id'] for i in d['identities'] if i['address']=='$EXT' and i['state']=='proven'), '')")
assert_nonempty "$PROVEN_ID"
assert_eq "200" "$(http_status -X DELETE -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/identity-links/$PROVEN_ID")"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/discussions/$DID")
assert_eq "sam|sam" "$(jpython "$RESP" "d.get('started_by_username','')+'|'+d['messages'][0].get('author_username','')")"

step "T59.4c" "Kai can now prove the handle; only what arrives afterwards is Kai's"
KAI_LINK=$(jpath "$(link "$KAI_TOKEN" kai "$EXT" "$INT")" "['identity_id']")
assert_nonempty "$KAI_LINK"
# Proving the link as it stands keeps Sam's ended proof, which prove_handle would replace.
psql_exec -c "UPDATE external_identities SET proven_at=now() WHERE id='$KAI_LINK';" >/dev/null
psql_exec -c "INSERT INTO discussion_messages (id, collective_id, discussion_id, author_external, author_status, body, outbox_id, inbound_integration_id)
              VALUES (gen_random_uuid(), '$C0', '$DID', '$EXT', 'unmapped', 'posted after the handover', gen_random_uuid(), '$INT');" >/dev/null
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/discussions/$DID")
assert_eq "sam|sam|kai" "$(jpython "$RESP" "'|'.join([d.get('started_by_username','')]+[next(m.get('author_username','') for m in d['messages'] if m['body']==b) for b in ('posted from slack','posted after the handover')])")"

# Cleanup
psql_exec -c "DELETE FROM discussion_bindings WHERE scope_id='$DID';" >/dev/null
psql_exec -c "DELETE FROM discussion_messages WHERE discussion_id='$DID';" >/dev/null
psql_exec -c "DELETE FROM discussions WHERE id='$DID';" >/dev/null
psql_exec -c "DELETE FROM identity_links WHERE address='$EXT';" >/dev/null
psql_exec -c "DELETE FROM external_identities WHERE address='$EXT';" >/dev/null
psql_exec -c "DELETE FROM integrations WHERE id='$INT';" >/dev/null

# --- Outbound: one address, two integrations on the same workspace (ADR-0135 §4) -----
# A member with TWO Slack integrations bound to the same workspace links the SAME
# user id to BOTH — so the outbound mirror resolves their handle whichever
# integration a thread syncs through. Before the per-integration unique key the
# second link silently overwrote the first (one row, wrong integration_id).
EXT2="U59INT$$"
INTA="a59e2e00-0000-0000-0000-000000000001"
INTB="a59e2e00-0000-0000-0000-000000000002"
psql_exec -c "DELETE FROM external_identities WHERE address='$EXT2';" >/dev/null
psql_exec -c "DELETE FROM integrations WHERE id IN ('$INTA','$INTB');" >/dev/null
psql_exec -c "INSERT INTO integrations (id, collective_id, kind, enabled_spines, display_name, credentials_encrypted, credentials_iv, owner_scope)
              VALUES ('$INTA','$C0','slack','{discuss}','c59-slack-a','\\x00','\\x00','collective'),
                     ('$INTB','$C0','slack','{discuss}','c59-slack-b','\\x00','\\x00','collective');" >/dev/null

step "T59.5" "Same Slack id links to TWO integrations — both succeed, two rows persist"
SAM_ID=$(psql_exec -c "SELECT id FROM partners WHERE username='sam' AND collective_id='$C0';" | xargs)
RA=$(link "$SAM_TOKEN" sam "$EXT2" "$INTA")
assert_nonempty "$(jpath "$RA" "['identity_id']")"
assert_nonempty "$(jpath "$(link "$SAM_TOKEN" sam "$EXT2" "$INTB")" "['identity_id']")"
assert_eq "2" "$(psql_count "external_identities WHERE address='$EXT2' AND partner_id='$SAM_ID'")"

step "T59.6" "Re-linking the same integration is idempotent — still two rows"
RA2=$(link "$SAM_TOKEN" sam "$EXT2" "$INTA")
assert_eq "$(jpath "$RA" "['identity_id']")" "$(jpath "$RA2" "['identity_id']")"
assert_eq "2" "$(psql_count "external_identities WHERE address='$EXT2'")"

step "T59.7" "Another member can link the same handle: a link alone holds nothing"
assert_nonempty "$(jpath "$(link "$KAI_TOKEN" kai "$EXT2" "$INTA")" "['identity_id']")"
assert_eq "3" "$(psql_count "external_identities WHERE address='$EXT2' AND proven_at IS NULL")"

# Cleanup
psql_exec -c "DELETE FROM external_identities WHERE address='$EXT2';" >/dev/null
psql_exec -c "DELETE FROM integrations WHERE id IN ('$INTA','$INTB');" >/dev/null

print_summary
