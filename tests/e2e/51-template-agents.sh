#!/usr/bin/env bash
# 51 — Seeded template agents, copy-on-create (ADR-0095).
#
# tell-me-a-joke / tell-me-a-secret stopped being Kai's seed rows and became
# COLLECTIVE-OWNED TEMPLATES (fixed UUIDs preserved): the moulds every new
# partner's workspace is cast from. Partner creation copies the CURRENT
# template set into the new workspace (fresh UUIDs, copied ACLs); a one-time
# backfill gave the existing cast the same copies. This chapter proves:
#
#   1. The templates sit at collective scope, flagged is_template, and the
#      cast holds partner-owned COPIES with fresh UUIDs + carried ACLs.
#   2. Templates are admin-curated: agent:manage_collective gates every edit
#      (the ADR-0094 gate); a plain partner is refused.
#   3. Copy-on-create ONLY — a template edit never touches an existing copy
#      ("no sync of new needed"); only FUTURE copies carry it.
#   4. The admin "seed templates to this partner" escape hatch re-casts a
#      deleted copy from the CURRENT template, and is idempotent.
#   5. HIDE ≠ delete: a partner can soft-hide their copy (drops from the
#      listing surfaces), it stays fully editable, and the mark is reversible.
#      Templates are not hideable (they never sit on a partner surface).
#
# Billing needs no new work here: copies are partner-owned, and the uncopied
# collective fixtures already bill the CALLER (ADR-0094, chapter 50).
#
# Kai is a collective admin (seed); Noor and Sam are plain partners.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 51 — Seeded template agents (ADR-0095)  =============="

KAI_TOKEN=$(acquire_token kai)
NOOR_TOKEN=$(acquire_token noor)
SAM_TOKEN=$(acquire_token sam)

KAI_ID="00000000-0000-0000-0000-000000000001"
NOOR_ID="00000000-0000-0000-0000-000000000002"
COLLECTIVE="c0"
JOKE_TEMPLATE="10000000-0000-0000-0000-000000000001"   # fixed UUID, preserved
SECRET_TEMPLATE="10000000-0000-0000-0000-000000000002" # fixed UUID, preserved

# Self-heal: earlier chapters legitimately delete partner copies (ch19 wipes
# Sam's/Noor's agents for its progress-level demo). The admin seed escape
# hatch is idempotent — run it so this chapter starts from the cast the
# backfill made, regardless of suite order.
curl -s -o /dev/null -X POST -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/partners/sam/seed-templates?collective_id=$COLLECTIVE&caller=$KAI_ID"
curl -s -o /dev/null -X POST -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/partners/noor/seed-templates?collective_id=$COLLECTIVE&caller=$KAI_ID"

# ---------------------------------------------------------------------------
# 51A — Templates at collective scope; the cast holds copies

step "T51.1" "tell-me-a-joke (…0001) is a collective-owned TEMPLATE in /v1/agents"
LIST=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents?collective_id=$COLLECTIVE")
ROW=$(jpython "$LIST" "json.dumps(next((a for a in d if a.get('agent_id')=='$JOKE_TEMPLATE'), {}))")
assert_eq "collective" "$(jpath "$ROW" "['owner_scope']")"

step "T51.2" "  …flagged is_template (the mould, not a cast)"
assert_eq "True" "$(jpython "$ROW" "d.get('is_template', False)")"

step "T51.3" "Kai's workspace holds his OWN tell-me-a-joke copy — a fresh UUID"
KAI_JOKE=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)
assert_nonempty "$KAI_JOKE"
step "T51.4" "  …distinct from the template's fixed UUID"
[ "$KAI_JOKE" != "$JOKE_TEMPLATE" ] && pass || fail "copy id equals the template id"

step "T51.5" "The copy carried the template's ACLs — Sam is denied on Kai's secret copy"
KAI_SECRET=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-secret)
REG=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agents/$KAI_SECRET/access")
assert_eq "open deny" "$(jpath "$REG" "['access']['reason']")"

step "T51.6" "  …and the copy has a real owner — Kai's override applies"
REG=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$KAI_SECRET/access")
assert_eq "owner" "$(jpath "$REG" "['access']['reason']")"

# ---------------------------------------------------------------------------
# 51B — Admin-curated templates (the ADR-0094 gate); no sync to copies

ORIG_PROMPT=$(jpath "$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_TEMPLATE")" "['system_prompt']")
ORIG_DESC=$(jpython "$LIST" "next(a.get('description','') for a in d if a.get('agent_id')=='$JOKE_TEMPLATE')")
SAM_PROMPT_BEFORE=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" \
  "$REGISTRY_URL/v1/workspaces/sam/agents?collective_id=$COLLECTIVE" \
  | python3 -c "import json,sys; d=json.load(sys.stdin); print(next(a['system_prompt'] for a in d['agents'] if a['name']=='tell-me-a-joke'))")

step "T51.7" "A collective admin (Kai) edits the template's description + prompt → 200"
EDIT=$(curl -s -o /dev/null -w "%{http_code}" -X PATCH \
  -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d '{"description":"T51 curated demo","system_prompt":"T51 V2 PROMPT — dad jokes only."}' \
  "$REGISTRY_URL/v1/agents/$JOKE_TEMPLATE?collective_id=$COLLECTIVE&caller=$KAI_ID")
assert_eq "200" "$EDIT"

step "T51.8" "  …and reads the edit back from the template"
BACK=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_TEMPLATE?collective_id=$COLLECTIVE")
assert_eq "T51 curated demo" "$(jpath "$BACK" "['description']")"

step "T51.9" "A plain partner (Noor) editing the template is refused → 403"
DENIED=$(curl -s -o /dev/null -w "%{http_code}" -X PATCH \
  -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json" \
  -d '{"description":"nope"}' \
  "$REGISTRY_URL/v1/agents/$JOKE_TEMPLATE?collective_id=$COLLECTIVE&caller=$NOOR_ID")
assert_eq "403" "$DENIED"

step "T51.10" "NO SYNC — Sam's existing copy is untouched by the template edit"
SAM_PROMPT_AFTER=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" \
  "$REGISTRY_URL/v1/workspaces/sam/agents?collective_id=$COLLECTIVE" \
  | python3 -c "import json,sys; d=json.load(sys.stdin); print(next(a['system_prompt'] for a in d['agents'] if a['name']=='tell-me-a-joke'))")
assert_eq "$SAM_PROMPT_BEFORE" "$SAM_PROMPT_AFTER"

# ---------------------------------------------------------------------------
# 51C — The admin seed escape hatch: re-cast from the CURRENT template

NOOR_JOKE=$(agent_id_by_name "$NOOR_TOKEN" noor tell-me-a-joke)
step "T51.11" "Noor deletes her joke copy (hers to delete — full CRUD)"
DEL=$(curl -s -X DELETE -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/agents/$NOOR_JOKE?collective_id=$COLLECTIVE")
assert_eq "ok" "$(jpath "$DEL" "['status']")"

step "T51.12" "An admin seeds her back → only the missing template is copied"
SEED=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/partners/noor/seed-templates?collective_id=$COLLECTIVE&caller=$KAI_ID")
assert_eq "['tell-me-a-joke']" "$(jpython "$SEED" "d['seeded']")"
step "T51.13" "  …her secret + scheduling-agent copies were skipped, never overwritten"
assert_eq "['scheduling-agent', 'tell-me-a-secret']" "$(jpython "$SEED" "d['skipped']")"

step "T51.14" "FUTURE copies carry the CURRENT template — Noor's fresh copy has the V2 prompt"
NOOR_PROMPT=$(curl -s -H "Authorization: Bearer $NOOR_TOKEN" \
  "$REGISTRY_URL/v1/workspaces/noor/agents?collective_id=$COLLECTIVE" \
  | python3 -c "import json,sys; d=json.load(sys.stdin); print(next(a['system_prompt'] for a in d['agents'] if a['name']=='tell-me-a-joke'))")
assert_eq "T51 V2 PROMPT — dad jokes only." "$NOOR_PROMPT"

step "T51.15" "Re-seeding is a no-op (idempotent — all names skipped)"
SEED2=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/partners/noor/seed-templates?collective_id=$COLLECTIVE&caller=$KAI_ID")
assert_eq "0" "$(jpython "$SEED2" "len(d['seeded'])")"

step "T51.16" "A plain partner cannot run the seed → 403"
DENIED=$(curl -s -o /dev/null -w "%{http_code}" -X POST -H "Authorization: Bearer $NOOR_TOKEN" \
  "$REGISTRY_URL/v1/partners/sam/seed-templates?collective_id=$COLLECTIVE&caller=$NOOR_ID")
assert_eq "403" "$DENIED"

step "T51.17" "Seeding an associate (no workspace) is refused cleanly → 409"
DENIED=$(curl -s -o /dev/null -w "%{http_code}" -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/partners/alex/seed-templates?collective_id=$COLLECTIVE&caller=$KAI_ID")
assert_eq "409" "$DENIED"

# ---------------------------------------------------------------------------
# 51D — Hide ≠ delete: reversible, keeps CRUD, never on a template

NOOR_SECRET=$(agent_id_by_name "$NOOR_TOKEN" noor tell-me-a-secret)
step "T51.18" "Noor hides her secret copy → 200"
HIDE=$(curl -s -X POST -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/agents/$NOOR_SECRET/hide?collective_id=$COLLECTIVE")
assert_eq "ok" "$(jpath "$HIDE" "['status']")"

step "T51.19" "  …hidden_at is set on her workspace listing (still listed — keep-CRUD)"
HIDDEN_AT=$(curl -s -H "Authorization: Bearer $NOOR_TOKEN" \
  "$REGISTRY_URL/v1/workspaces/noor/agents?collective_id=$COLLECTIVE" \
  | python3 -c "import json,sys; d=json.load(sys.stdin); print(next(a.get('hidden_at','') for a in d['agents'] if a['name']=='tell-me-a-secret'))")
assert_nonempty "$HIDDEN_AT"

step "T51.20" "  …the hidden copy stays fully editable (hide ≠ delete)"
EDIT=$(curl -s -o /dev/null -w "%{http_code}" -X PATCH \
  -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json" \
  -d '{"description":"my secret keeper"}' \
  "$REGISTRY_URL/v1/agents/$NOOR_SECRET?collective_id=$COLLECTIVE")
assert_eq "200" "$EDIT"

step "T51.21" "Unhide restores it — the mark is reversible"
UNHIDE=$(curl -s -X POST -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/agents/$NOOR_SECRET/unhide?collective_id=$COLLECTIVE")
assert_eq "False" "$(jpython "$UNHIDE" "d['hidden']")"

step "T51.22" "Hiding a TEMPLATE is refused → 400 (no partner surface to hide from)"
DENIED=$(curl -s -o /dev/null -w "%{http_code}" -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/agents/$JOKE_TEMPLATE/hide?collective_id=$COLLECTIVE&caller=$KAI_ID")
assert_eq "400" "$DENIED"

step "T51.23" "Sam cannot hide Noor's copy → 403 (her copy, her mark)"
DENIED=$(curl -s -o /dev/null -w "%{http_code}" -X POST -H "Authorization: Bearer $SAM_TOKEN" \
  "$REGISTRY_URL/v1/agents/$NOOR_SECRET/hide?collective_id=$COLLECTIVE")
assert_eq "403" "$DENIED"

# ---------------------------------------------------------------------------
# Cleanup — restore the template, then re-cast Noor's joke copy from it so the
# suite leaves the cast exactly as the backfill made it.

curl -s -o /dev/null -X PATCH -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "$(python3 -c "import json; print(json.dumps({'description': '''$ORIG_DESC''', 'system_prompt': '''$ORIG_PROMPT'''}))")" \
  "$REGISTRY_URL/v1/agents/$JOKE_TEMPLATE?collective_id=$COLLECTIVE&caller=$KAI_ID"
NOOR_JOKE_V2=$(agent_id_by_name "$NOOR_TOKEN" noor tell-me-a-joke)
curl -s -o /dev/null -X DELETE -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/agents/$NOOR_JOKE_V2?collective_id=$COLLECTIVE"
curl -s -o /dev/null -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/partners/noor/seed-templates?collective_id=$COLLECTIVE&caller=$KAI_ID"
curl -s -o /dev/null -X PATCH -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json" \
  -d '{"description":"Returns a secret. Restricted to Kai only."}' \
  "$REGISTRY_URL/v1/agents/$NOOR_SECRET?collective_id=$COLLECTIVE"

print_summary
