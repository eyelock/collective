#!/usr/bin/env bash
# 47 — The Store spine (ADR-0079). Workspace-owned, plural, adapter-backed stores
# with context bindings. Registry-side slice 1: schema, adapters, API, e2e.
#
# Walks the model end to end through the real registry:
#   - Kai creates a native store; lists it; a second store proves "plural"
#   - Uploads a file (multipart -> workspace-encrypted bytes) and creates a link
#   - Streams the file back through the adapter (decrypts) and resolves the link
#   - Binds the store to a COLLABORATION (Sam's ask of Kai's agent, an interactions
#     row) -> Sam (a party) reads the store's items; Noor (non-party) is SILENTLY
#     denied (404, never a 403 that confirms existence)
#   - Binds the store to a PROJECT -> the project member reads; a non-member denied
#   - References a single item into a conversation (item-grain binding)
#   - Binds a store to Kai's AGENT (ADR-0082, context_kind=agent, narrowed to the RUNTIME
#     grain by ADR-0085): owner lists the set; an item->agent reference is refused (only a
#     whole store binds); a non-owner is silently denied the set (curation is owner-private);
#     unbind clears it. The agent grain no longer materialises in the bundle (asserted ch41).
#   - Packages a store WITH A SKILL (ADR-0085, context_kind=skill, the packaging grain):
#     owner lists the set; an item->skill reference is refused; a cross-owner is denied;
#     unbind clears it. The EXPORT half (the store's items FLAT in skills/<name>/references/)
#     is asserted in ch41, which clones the bundle.
#   - github-repo backend: a store needs repo + integration; a WRITE to it is
#     rejected (read/reference only at rung 1). Live GitHub is not reachable in
#     e2e, so the github read/list path is unit-tested (store_github_test.go) with
#     a fake; here we assert the capability seam (create + write-refusal).
#   - Delete an item REPORTS removed references (never strands a bound context
#     silently); delete a store cascades.
#   - Binds a store to a REVIEW and a CONSULTANCY (ADR-0084): the central party
#     resolver makes both bindable; a party reads the bound crate, a non-party is
#     silently denied, and BOTH parties may bring their own crates (the other
#     party binds their own store; unbind clears it).
#
# Party resolution is now the central resolver (ADR-0084): one Parties(kind,id)
# over PUBLIC ids — collaboration (ask caller+owner), project (role_assignments),
# review (asker+target), consultancy (provider+client). It absorbed the old
# ADR-0074 per-kind store guards.
#
# Requires the full stack on a FRESH database: registry (:7101) + the concierge/
# gateway broker (to mint the interactions ask) + Keycloak. The native backend
# needs COLLECTIVE_ROOT_KEY set on the registry (dev: all-zeros).
#
# Teardown leaves no residue: every store / item / binding / project this run
# created is removed up front (deterministic re-run) and at the end (#130 pattern).

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 47 — The Store spine  ================================="

KAI_TOKEN=$(acquire_token kai dev)
SAM_TOKEN=$(acquire_token sam dev)
NOOR_TOKEN=$(acquire_token noor dev)

# ADR-0095: the fixed-UUID joke/secret rows are collective TEMPLATES now —
# owner semantics (override, inbox routing, attribution, publish, shares)
# live on KAI'S OWN COPY, resolved by name.
JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)

KAI_WS="kai"                                       # Kai's workspace slug (= username)
PROJ_SLUG="e2e-c47-stores"
S1_NAME="e2e-c47 Store A"
S2_NAME="e2e-c47 Store B"
GH_NAME="e2e-c47 Repo Store"
S3_NAME="e2e-c47 Bucket Store"
S3_INTEG_NAME="e2e-c47 S3"
SAM_STORE_NAME="e2e-c47 Sam Store"     # the OTHER party's crate (ADR-0084: both sides bring crates)
REVIEW_TOPIC="e2e-c47 review binding"  # the bindable review (ADR-0084)
CONSULT_TOPIC="e2e-c47 consult binding" # the bindable consultancy (ADR-0084)
SKILL_NAME="e2e-c47-packaged-skill"

# s3 backend (ADR-0079 third adapter). The registry decrypts the integration creds,
# so they must reach MinIO from where the REGISTRY runs: S3_ENDPOINT_URL (defaults
# to the host MinIO for a local `docker run`, overridden to http://minio:9000 by the
# acceptance overlay where the registry is a container). S3_PROBE_URL is where THIS
# host script checks reachability + seeds the bucket.
: "${S3_PROBE_URL:=http://localhost:9000}"
: "${S3_ENDPOINT_URL:=$S3_PROBE_URL}"
: "${S3_ACCESS_KEY:=minioadmin}"
: "${S3_SECRET_KEY:=minioadmin}"
: "${S3_BUCKET:=collective-store}"
: "${GATEWAY_URL:=http://localhost:7100}"

get()   { curl -s --max-time 8 -H "Authorization: Bearer $1" "$2"; }
post()  { curl -s --max-time 8 -X POST -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -d "$3" "$2"; }
del()   { curl -s --max-time 8 -X DELETE -H "Authorization: Bearer $1" "$2"; }
st()    { http_status "$@"; }

# ---- pre-clean residue from a prior run (deterministic re-run) --------------
cleanup() {
  # stores (+ items/bindings cascade) this run created, by name in Kai's ws. The
  # LIKE on each base name also catches the "(renamed)" variant T47.32 produces,
  # so a renamed store never survives teardown to collide on the next run.
  psql_exec -c "DELETE FROM stores
                WHERE (name LIKE '$S1_NAME%' OR name LIKE '$S2_NAME%' OR name LIKE '$GH_NAME%' OR name LIKE '$S3_NAME%')
                AND workspace_id=(SELECT id FROM workspaces WHERE slug='$KAI_WS');" >/dev/null 2>&1
  # the OTHER party's crate (ADR-0084) in Sam's workspace.
  psql_exec -c "DELETE FROM stores WHERE name LIKE '$SAM_STORE_NAME%'
                AND workspace_id=(SELECT id FROM workspaces WHERE slug='sam');" >/dev/null 2>&1
  # the bindable review + consultancy this run created (turns cascade ON DELETE).
  psql_exec -c "DELETE FROM review_threads WHERE topic='$REVIEW_TOPIC';" >/dev/null 2>&1
  psql_exec -c "DELETE FROM consultancy_engagements WHERE topic='$CONSULT_TOPIC';" >/dev/null 2>&1
  # the review/consultancy interactions those lifecycle events emitted.
  psql_exec -c "DELETE FROM interactions WHERE request_payload::text LIKE '%$REVIEW_TOPIC%' OR request_payload::text LIKE '%$CONSULT_TOPIC%';" >/dev/null 2>&1
  # the project + its membership/role rows.
  psql_exec -c "DELETE FROM role_assignments WHERE scope_type='project'
                AND scope_id IN (SELECT id FROM projects WHERE slug='$PROJ_SLUG');" >/dev/null 2>&1
  psql_exec -c "DELETE FROM projects WHERE slug='$PROJ_SLUG';" >/dev/null 2>&1
  # the seeded/brokered collaboration ask (by the e2e marker query).
  psql_exec -c "DELETE FROM interactions WHERE caller_partner='00000000-0000-0000-0000-000000000003' AND request_payload->>'query'='store e2e';" >/dev/null 2>&1
  # any partner_integration this run registered for the github-repo store.
  psql_exec -c "DELETE FROM integrations WHERE display_name='e2e-c47 GH';" >/dev/null 2>&1
  # the s3 integration this run registered (the s3 store FKs it — drop the store first
  # above, then the integration here).
  psql_exec -c "DELETE FROM integrations WHERE display_name='$S3_INTEG_NAME';" >/dev/null 2>&1
  # the skill this run created for the packaging-grain section (bindings cascade).
  psql_exec -c "DELETE FROM skills WHERE name='$SKILL_NAME'
                AND workspace_id=(SELECT id FROM workspaces WHERE slug='$KAI_WS');" >/dev/null 2>&1
}
cleanup

# ---------------------------------------------------------------------------
# 47A — Stores are workspace-owned and PLURAL
# ---------------------------------------------------------------------------
step "T47.1" "Kai creates a native store → 200 + store_id"
S1=$(post "$KAI_TOKEN" "$REGISTRY_URL/v1/workspaces/$KAI_WS/stores" "{\"name\":\"$S1_NAME\"}")
assert_eq "ok" "$(jpath "$S1" "['status']")"
S1_ID=$(jpath "$S1" "['store_id']")

step "T47.2" "  …a second store proves plural-per-workspace"
S2=$(post "$KAI_TOKEN" "$REGISTRY_URL/v1/workspaces/$KAI_WS/stores" "{\"name\":\"$S2_NAME\"}")
assert_eq "ok" "$(jpath "$S2" "['status']")"

step "T47.3" "Kai lists his stores → both present, backend=native"
LS=$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/workspaces/$KAI_WS/stores")
assert_eq "True" "$(jpython "$LS" "any(s['name']=='$S1_NAME' and s['backend']=='native' for s in d['stores'])")"

step "T47.4" "A non-owner (Sam) cannot list Kai's stores → 404 silent denial"
assert_eq "404" "$(st -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/$KAI_WS/stores")"

# ---------------------------------------------------------------------------
# 47B — Items: file (encrypted bytes) + link
# ---------------------------------------------------------------------------
step "T47.5" "Kai uploads a file → bytes are workspace-encrypted at rest"
TMPF=$(mktemp); printf 'the store contents — secret blueprint\n' > "$TMPF"
UP=$(curl -s --max-time 8 -X POST -H "Authorization: Bearer $KAI_TOKEN" \
      -F "file=@$TMPF;type=text/plain" -F "title=Blueprint" \
      "$REGISTRY_URL/v1/stores/$S1_ID/items")
assert_eq "ok" "$(jpath "$UP" "['status']")"
ITEM_ID=$(jpath "$UP" "['item_id']")
rm -f "$TMPF"

step "T47.6" "  …the bytes are NOT stored in plaintext (content_encrypted is set, no plaintext column)"
assert_eq "1" "$(psql_count "store_items WHERE id='$ITEM_ID' AND content_encrypted IS NOT NULL AND content_iv IS NOT NULL")"

step "T47.7" "Kai creates a link item (backend-independent)"
LK=$(post "$KAI_TOKEN" "$REGISTRY_URL/v1/stores/$S1_ID/items" '{"title":"Spec site","url":"https://example.com/spec"}')
assert_eq "ok" "$(jpath "$LK" "['status']")"
LINK_ID=$(jpath "$LK" "['item_id']")

step "T47.8" "Kai streams the file back through the adapter → plaintext round-trips (decrypt)"
BODY=$(curl -s --max-time 8 -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/items/$ITEM_ID/content")
assert_eq "True" "$(jpython "{\"x\":$(python3 -c 'import json,sys;print(json.dumps(sys.stdin.read()))' <<<"$BODY")}" "'secret blueprint' in d['x']")"

step "T47.9" "  …the link item resolves to its URL, not bytes"
LC=$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/items/$LINK_ID/content")
assert_eq "https://example.com/spec" "$(jpath "$LC" "['url']")"

# ---------------------------------------------------------------------------
# 47C — Bind to a COLLABORATION (an ask) → party reads, non-party silent-denied
# ---------------------------------------------------------------------------
# The collaboration is an interactions ask (sam -> kai's agent). Prefer the live
# concierge broker; if it is not reachable (registry-only stacks), seed the row
# directly via psql — the store party-guard reads interactions.caller_partner /
# owner_partner regardless of how the row got there (ADR-0074). Either way the
# parties are sam (caller) and kai (owner).
step "T47.10" "Sam asks Kai's agent (mints an interactions collaboration)"
ASK=$(post "$SAM_TOKEN" "$CONCIERGE_URL/v1/concierge/broker" "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"query\":\"Tell me a joke for the store e2e\"}}")
IID=$(jpath "$ASK" "['interaction_id']" 2>/dev/null)
if ! echo "$IID" | grep -Eq '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'; then
  # Broker unavailable — seed the ask directly (sam caller, kai owner).
  IID=$(psql_exec -c "INSERT INTO interactions
    (collective_id, outbox_id, caller_partner, agent_id, agent_name, owner_partner, engagement_level, status, request_payload, occurred_at)
    VALUES ((SELECT id FROM collectives WHERE slug='c0'), gen_random_uuid(),
            '00000000-0000-0000-0000-000000000003','$JOKE_ID','tell-me-a-joke',
            '00000000-0000-0000-0000-000000000001','assistant','answered',
            '{\"query\":\"store e2e\"}'::jsonb, now())
    RETURNING outbox_id;" | grep -oE '[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}' | head -1)
fi
echo "$IID" | grep -Eq '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' && pass || fail "no interaction id: '$IID'"
# The broker returns the outbox_id synchronously; the logger drains the
# interactions row (which the party guard reads) on its ~500ms cycle. Wait for the
# row to exist before binding/reading so the party check resolves a real ask.
for _ in $(seq 1 20); do
  [ "$(psql_count "interactions WHERE outbox_id='$IID'")" = "1" ] && break
  sleep 0.5
done

step "T47.11" "Kai binds his store to that collaboration (store-grain, live)"
B1=$(post "$KAI_TOKEN" "$REGISTRY_URL/v1/stores/$S1_ID/bindings" "{\"grain\":\"store\",\"context_kind\":\"collaboration\",\"context_id\":\"$IID\"}")
assert_eq "ok" "$(jpath "$B1" "['status']")"

step "T47.12" "Sam (a party to the ask) can now READ the bound store's items"
# GET /v1/stores/{id}/items is a bare array (ADR-0139), not a {items: [...]} envelope.
SAM_ITEMS=$(get "$SAM_TOKEN" "$REGISTRY_URL/v1/stores/$S1_ID/items")
assert_eq "True" "$(jpython "$SAM_ITEMS" "any(i['item_id']=='$ITEM_ID' for i in d)")"

step "T47.13" "  …Sam can stream the bound file's content too"
assert_eq "200" "$(st -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/items/$ITEM_ID/content")"

step "T47.14" "Noor (NOT a party) is silently denied the store's items → 404"
assert_eq "404" "$(st -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/stores/$S1_ID/items")"

step "T47.15" "  …and silently denied the item content → 404 (no existence leak)"
assert_eq "404" "$(st -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/items/$ITEM_ID/content")"

# ---------------------------------------------------------------------------
# 47D — Bind to a PROJECT → member reads, non-member denied
# ---------------------------------------------------------------------------
step "T47.16" "Kai creates a project and adds Noor as a member"
PJ=$(post "$KAI_TOKEN" "$REGISTRY_URL/v1/projects" "{\"slug\":\"$PROJ_SLUG\",\"display_name\":\"Stores project\"}")
PJ_ID=$(jpath "$PJ" "['project_id']")
assert_nonempty "$PJ_ID"
step "T47.16b" "  …Noor is added as a project member"
assert_eq "ok" "$(jpath "$(post "$KAI_TOKEN" "$REGISTRY_URL/v1/projects/$PROJ_SLUG/members" '{"username":"noor","role_slug":"project.member"}')" "['status']")"

step "T47.17" "Kai binds store B to the project (by project id)"
S2_ID=$(jpython "$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/workspaces/$KAI_WS/stores")" "next(s['store_id'] for s in d['stores'] if s['name']=='$S2_NAME')")
B2=$(post "$KAI_TOKEN" "$REGISTRY_URL/v1/stores/$S2_ID/bindings" "{\"grain\":\"store\",\"context_kind\":\"project\",\"context_id\":\"$PJ_ID\"}")
assert_eq "ok" "$(jpath "$B2" "['status']")"

step "T47.18" "Noor (project member) can read store B's items → 200"
assert_eq "200" "$(st -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/stores/$S2_ID/items")"

step "T47.19" "Sam (NOT a project member, NOT bound) is silently denied store B → 404"
assert_eq "404" "$(st -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/stores/$S2_ID/items")"

# ---------------------------------------------------------------------------
# 47E — Item-grain reference into a conversation
# ---------------------------------------------------------------------------
step "T47.20" "Kai references a single item into the collaboration (item-grain)"
B3=$(post "$KAI_TOKEN" "$REGISTRY_URL/v1/stores/$S1_ID/bindings" "{\"grain\":\"item\",\"item_id\":\"$LINK_ID\",\"context_kind\":\"collaboration\",\"context_id\":\"$IID\"}")
assert_eq "ok" "$(jpath "$B3" "['status']")"

step "T47.21" "  …Sam (a party) can read the referenced item's metadata → 200"
assert_eq "200" "$(st -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/items/$LINK_ID")"

step "T47.22" "Kai lists the store's bindings → store-grain + item-grain both present"
BL=$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/stores/$S1_ID/bindings")
assert_eq "True" "$(jpython "$BL" "any(b['grain']=='store' for b in d['bindings']) and any(b['grain']=='item' for b in d['bindings'])")"

# ---------------------------------------------------------------------------
# 47H — Slice-2 read side: the context-scoped read + the store-context index that
#       the web Store section and the 🗃 store chip are built on. (The web tier
#       itself is OIDC-only — no token session bypass — so the page-content
#       assertions live in the Go render tests, services/web/handlers_*store*_test.go;
#       here we assert the read contracts those surfaces depend on, end to end.)
# ---------------------------------------------------------------------------
step "T47.29" "A party reads the collaboration's store payload (the Store section's read)"
CS=$(get "$SAM_TOKEN" "$REGISTRY_URL/v1/contexts/collaboration/$IID/stores")
assert_eq "True" "$(jpython "$CS" "any(s['name']=='$S1_NAME' for s in d['stores'])")"
step "T47.29b" "  …and sees the bound store's items inside that payload"
assert_eq "True" "$(jpython "$CS" "any(i['item_id']=='$ITEM_ID' for s in d['stores'] for i in s['items'])")"
step "T47.29c" "  …and the item-grain referenced item is listed too"
assert_eq "True" "$(jpython "$CS" "any(i['item_id']=='$LINK_ID' for i in d['items'])")"

step "T47.30" "A non-party is silently denied the context store payload → 404 (no Store section)"
assert_eq "404" "$(st -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/contexts/collaboration/$IID/stores")"

step "T47.31" "Kai's store-context index lists this collaboration (the 🗃 chip's one read)"
MC=$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/me/store-contexts")
assert_eq "True" "$(jpython "$MC" "any(c['context_id']=='$IID' for c in d['contexts'])")"

step "T47.32" "Kai renames store A (the library page's edit) → 200 + new name"
RN=$(curl -s --max-time 8 -X PATCH -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"name\":\"$S1_NAME (renamed)\"}" "$REGISTRY_URL/v1/stores/$S1_ID")
assert_eq "ok" "$(jpath "$RN" "['status']")"
step "T47.32b" "  …the list reflects the new name + the item count"
LS2=$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/workspaces/$KAI_WS/stores")
assert_eq "True" "$(jpython "$LS2" "any(s['name']=='$S1_NAME (renamed)' and s.get('item_count',0)>=1 for s in d['stores'])")"

# Optional web-tier smoke: if a web instance is reachable, the Stores nav route
# must exist and (unauthenticated) redirect to login — proving the surface is
# wired without forcing a browser OIDC dance into curl. Skipped when WEB_URL is
# unset/unreachable (the default chapter-47 stack is registry + broker only).
if [ -n "${WEB_URL:-}" ] && curl -s --max-time 3 -o /dev/null "$WEB_URL/health" 2>/dev/null; then
  step "T47.33" "Web: the Stores library route is wired (unauth → login redirect)"
  WSTAT=$(curl -s --max-time 5 -o /dev/null -w '%{http_code}' "$WEB_URL/workspace/stores")
  if [ "$WSTAT" = "302" ] || [ "$WSTAT" = "303" ]; then pass; else fail "expected a login redirect from /workspace/stores, got $WSTAT"; fi
fi

# ---------------------------------------------------------------------------
# 47F — github-repo backend: capability seam (read/reference, no write)
# ---------------------------------------------------------------------------
step "T47.23" "A github-repo store needs repo + partner_integration → bare request rejected (400)"
assert_eq "400" "$(st -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"name\":\"$GH_NAME\",\"backend\":\"github-repo\"}" "$REGISTRY_URL/v1/workspaces/$KAI_WS/stores")"

# Register a github integration for Kai so a github-repo store can be created.
# (No live GitHub: the read/list path is unit-tested with a fake; here we prove the
#  capability seam — create + write-refusal.)
INTEG_ID=$(psql_exec -c "INSERT INTO integrations
  (collective_id, partner_id, workspace_id, kind, enabled_spines, display_name, credentials_encrypted, credentials_iv)
  VALUES ((SELECT id FROM collectives WHERE slug='c0'),
          '00000000-0000-0000-0000-000000000001',
          (SELECT id FROM workspaces WHERE slug='$KAI_WS'),
          'github','{store}','e2e-c47 GH','\\x00','\\x00')
  RETURNING id;" | grep -oE '[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}' | head -1)

step "T47.24" "Kai creates a github-repo store with repo + integration → 200"
GH=$(post "$KAI_TOKEN" "$REGISTRY_URL/v1/workspaces/$KAI_WS/stores" \
  "{\"name\":\"$GH_NAME\",\"backend\":\"github-repo\",\"repo\":\"octocat/hello\",\"partner_integration_id\":\"$INTEG_ID\"}")
assert_eq "ok" "$(jpath "$GH" "['status']")"
GH_ID=$(jpath "$GH" "['store_id']")

step "T47.25" "A WRITE to the github-repo store is rejected (read/reference only at rung 1) → 400"
assert_eq "400" "$(st -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"title":"x","url":"https://e.x"}' "$REGISTRY_URL/v1/stores/$GH_ID/items")"

# ---------------------------------------------------------------------------
# 47G — Delete behaviour: report references, never strand silently
# ---------------------------------------------------------------------------
step "T47.26" "Deleting the referenced item REPORTS removed_references (not silent)"
DI=$(del "$KAI_TOKEN" "$REGISTRY_URL/v1/items/$LINK_ID")
assert_eq "ok" "$(jpath "$DI" "['status']")"
step "T47.26b" "  …and reports exactly 1 removed reference"
assert_eq "1" "$(jpath "$DI" "['removed_references']")"

step "T47.27" "  …the item's references are gone (the conversation isn't left dangling)"
assert_eq "0" "$(psql_count "store_bindings WHERE item_id='$LINK_ID'")"

step "T47.28" "Deleting a store cascades its items + bindings"
assert_eq "ok" "$(jpath "$(del "$KAI_TOKEN" "$REGISTRY_URL/v1/stores/$GH_ID")" "['status']")"
step "T47.28b" "  …the store row is gone"
assert_eq "0" "$(psql_count "stores WHERE id='$GH_ID'")"

# ---------------------------------------------------------------------------
# 47I — s3 backend (ADR-0079 third adapter): full read-write against a real
#       S3-compatible bucket (MinIO). Gated on MinIO reachability (the T27.0
#       fail-fast pattern) so the chapter still runs on dev stacks WITHOUT MinIO:
#       if :9000 isn't there, this section is SKIPPED, not failed.
# ---------------------------------------------------------------------------
step "T47.34" "MinIO is reachable on :9000 (else skip the s3 section)"
S3_UP=0
if curl -s --max-time 3 -o /dev/null "$S3_PROBE_URL/minio/health/live" 2>/dev/null; then
  S3_UP=1; pass
else
  skip "no MinIO at $S3_PROBE_URL — run one with: docker run -p 9000:9000 -e MINIO_ROOT_USER=$S3_ACCESS_KEY -e MINIO_ROOT_PASSWORD=$S3_SECRET_KEY minio/minio server /data"
fi

if [ "$S3_UP" = "1" ]; then
  # Ensure the bucket exists (idempotent) using a one-shot mc container; if Docker
  # isn't available the bucket may already be seeded by the acceptance overlay.
  if command -v docker >/dev/null 2>&1; then
    docker run --rm --network host --entrypoint /bin/sh minio/mc -c \
      "mc alias set local $S3_PROBE_URL $S3_ACCESS_KEY $S3_SECRET_KEY >/dev/null 2>&1 && mc mb -p local/$S3_BUCKET >/dev/null 2>&1; true" >/dev/null 2>&1 || true
  fi

  KAI_WS_ID=$(psql_exec -c "SELECT id FROM workspaces WHERE slug='$KAI_WS';" | grep -oE '[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}' | head -1)

  step "T47.35" "Kai registers an s3 partner-integration (creds encrypted by the gateway)"
  S3_CREDS=$(python3 -c "import json,sys; print(json.dumps({'endpoint_url':sys.argv[1],'access_key':sys.argv[2],'secret_key':sys.argv[3],'bucket':sys.argv[4]}))" \
    "$S3_ENDPOINT_URL" "$S3_ACCESS_KEY" "$S3_SECRET_KEY" "$S3_BUCKET")
  INTEG=$(post "$KAI_TOKEN" "$GATEWAY_URL/v1/integrations" \
    "{\"kind\":\"s3\",\"enabled_spines\":[\"store\"],\"display_name\":\"$S3_INTEG_NAME\",\"workspace_id\":\"$KAI_WS_ID\",\"credentials\":$S3_CREDS}")
  S3_INTEG_ID=$(jpath "$INTEG" "['id']" 2>/dev/null)
  echo "$S3_INTEG_ID" | grep -Eq '^[0-9a-f-]{36}$' && pass || fail "no integration id: $INTEG"

  step "T47.36" "Kai creates an s3-backed store bound to that integration → 200"
  S3=$(post "$KAI_TOKEN" "$REGISTRY_URL/v1/workspaces/$KAI_WS/stores" \
    "{\"name\":\"$S3_NAME\",\"backend\":\"s3\",\"partner_integration_id\":\"$S3_INTEG_ID\",\"repo\":\"$S3_BUCKET/c47\"}")
  assert_eq "ok" "$(jpath "$S3" "['status']")"
  S3_ID=$(jpath "$S3" "['store_id']")

  step "T47.37" "Kai uploads a file THROUGH Collective INTO the bucket → 200 (no DB bytes)"
  TMPS=$(mktemp); printf 'store bytes in the partner bucket\n' > "$TMPS"
  S3UP=$(curl -s --max-time 12 -X POST -H "Authorization: Bearer $KAI_TOKEN" \
        -F "file=@$TMPS;type=text/plain;filename=bucket-blueprint.txt" \
        "$REGISTRY_URL/v1/stores/$S3_ID/items")
  assert_eq "ok" "$(jpath "$S3UP" "['status']")"
  S3_ITEM=$(jpath "$S3UP" "['item_id']")
  rm -f "$TMPS"

  step "T47.37b" "  …the s3 item carries NO content_encrypted (bytes live in the bucket)"
  assert_eq "1" "$(psql_count "store_items WHERE id='$S3_ITEM' AND content_encrypted IS NULL")"

  step "T47.38" "Kai lists the store → items come live FROM the bucket (adapter list)"
  # GET /v1/stores/{id}/items is a bare array (ADR-0139); backend rides the
  # X-Store-Backend header, not the body.
  S3LS=$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/stores/$S3_ID/items")
  S3_BACKEND_HDR=$(curl -s --max-time 8 -D - -o /dev/null -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/stores/$S3_ID/items" | grep -i '^x-store-backend:' | tr -d '\r' | awk '{print $2}')
  assert_eq "True" "$([ "$S3_BACKEND_HDR" = "s3" ] && jpython "$S3LS" "any(i['title']=='bucket-blueprint.txt' for i in d)" || echo False)"

  step "T47.39" "Kai streams the file back THROUGH the adapter (from the bucket) → bytes round-trip"
  S3BODY=$(curl -s --max-time 12 -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/items/$S3_ITEM/content")
  assert_eq "True" "$(jpython "{\"x\":$(python3 -c 'import json,sys;print(json.dumps(sys.stdin.read()))' <<<"$S3BODY")}" "'partner bucket' in d['x']")"

  step "T47.40" "Kai binds the s3 store to the collaboration → a party (Sam) can read it"
  S3B=$(post "$KAI_TOKEN" "$REGISTRY_URL/v1/stores/$S3_ID/bindings" "{\"grain\":\"store\",\"context_kind\":\"collaboration\",\"context_id\":\"$IID\"}")
  assert_eq "ok" "$(jpath "$S3B" "['status']")"
  step "T47.40b" "  …Sam (a party) reads the s3 store's items live → 200"
  assert_eq "200" "$(st -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/stores/$S3_ID/items")"
  step "T47.41" "  …Noor (NOT a party) is silently denied the s3 store → 404"
  assert_eq "404" "$(st -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/stores/$S3_ID/items")"

  step "T47.42" "Kai deletes the s3 object through Collective → 200 (object removed from the bucket)"
  assert_eq "ok" "$(jpath "$(del "$KAI_TOKEN" "$REGISTRY_URL/v1/items/$S3_ITEM")" "['status']")"
  step "T47.42b" "  …a re-list no longer shows the deleted object"
  S3LS2=$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/stores/$S3_ID/items")
  assert_eq "False" "$(jpython "$S3LS2" "any(i['title']=='bucket-blueprint.txt' for i in d)")"

  step "T47.43" "Deleting the s3 store cascades its rows + bindings → 200"
  assert_eq "ok" "$(jpath "$(del "$KAI_TOKEN" "$REGISTRY_URL/v1/stores/$S3_ID")" "['status']")"
fi

# ---------------------------------------------------------------------------
# 47J — Bind a store to MY AGENT (ADR-0082): the grounding rung. The bound store's
#       items travel in the agent's YNH bundle (the export half is asserted in ch41,
#       which clones the bundle). Here: the binding lifecycle + the owner-private guard
#       (an agent's grounding set is curation, not sharing — not enumerable by others).
# ---------------------------------------------------------------------------
step "T47.44" "Kai grounds his agent with store A (store-grain, context_kind=agent)"
AB=$(post "$KAI_TOKEN" "$REGISTRY_URL/v1/stores/$S1_ID/bindings" "{\"grain\":\"store\",\"context_kind\":\"agent\",\"context_id\":\"$JOKE_ID\"}")
assert_eq "ok" "$(jpath "$AB" "['status']")"

step "T47.45" "Kai (owner) lists the agent's grounding stores → store A present, with item count"
AG=$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/stores")
assert_eq "True" "$(jpython "$AG" "any(s['store_id']=='$S1_ID' and s.get('item_count',0)>=1 for s in d['stores'])")"
AB_BINDING=$(jpython "$AG" "next(s['binding_id'] for s in d['stores'] if s['store_id']=='$S1_ID')")

step "T47.46" "An item-grain reference to an agent is rejected (only a whole store grounds) → 400"
assert_eq "400" "$(st -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"grain\":\"item\",\"item_id\":\"$ITEM_ID\",\"context_kind\":\"agent\",\"context_id\":\"$JOKE_ID\"}" \
  "$REGISTRY_URL/v1/stores/$S1_ID/bindings")"

step "T47.47" "Sam (does NOT own Kai's agent) is silently denied the agent's grounding set → 404"
assert_eq "404" "$(st -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/stores")"

step "T47.48" "Unbinding the grounding clears it → the agent has no grounding stores"
assert_eq "ok" "$(jpath "$(del "$KAI_TOKEN" "$REGISTRY_URL/v1/bindings/$AB_BINDING")" "['status']")"
step "T47.48b" "  …the agent's grounding list is now empty"
AG2=$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/stores")
assert_eq "False" "$(jpython "$AG2" "any(s['store_id']=='$S1_ID' for s in d['stores'])")"

# ---------------------------------------------------------------------------
# 47K — Review + Consultancy as bindable Store contexts (ADR-0084). The central
#       party resolver makes a review (asker+target) and a consultancy
#       (provider+client) bindable: a party reads bound stores, a non-party is
#       silently denied, and BOTH parties may bring their own crates.
# ---------------------------------------------------------------------------
SAM_ID="00000000-0000-0000-0000-000000000003"   # the asker (review) / client (consultancy)
KAI_ID="00000000-0000-0000-0000-000000000001"   # the target (review) / provider (consultancy)
SAM_WS="sam"                                     # Sam's workspace slug (= username)
: "${SAM_ID:?}" "${KAI_ID:?}"                    # parties asserted via the gateway flows below

step "T47.49" "Sam opens a review of Kai's agent (asker=Sam, target=Kai)"
ROPEN=$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/interactions" \
  "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"review\",\"payload\":{\"topic\":\"$REVIEW_TOPIC\",\"text\":\"opening turn for store binding\"}}")
RID=$(jpath "$ROPEN" "['thread_id']")
echo "$RID" | grep -Eq '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' && pass || fail "no thread_id: $ROPEN"

step "T47.50" "Kai binds store A to the review (public id = thread id)"
RB=$(post "$KAI_TOKEN" "$REGISTRY_URL/v1/stores/$S1_ID/bindings" "{\"grain\":\"store\",\"context_kind\":\"review\",\"context_id\":\"$RID\"}")
assert_eq "ok" "$(jpath "$RB" "['status']")"

step "T47.51" "Sam (a party to the review) reads the review's store payload → store A present"
# Match on store_id (stable): store A was renamed in T47.32, so its NAME has drifted.
RCS=$(get "$SAM_TOKEN" "$REGISTRY_URL/v1/contexts/review/$RID/stores")
assert_eq "True" "$(jpython "$RCS" "any(s['store_id']=='$S1_ID' for s in d['stores'])")"
step "T47.51b" "  …and Sam can read the bound store's items through the review binding → 200"
assert_eq "200" "$(st -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/stores/$S1_ID/items")"

step "T47.52" "Noor (NOT a party to the review) is silently denied the review's store payload → 404"
assert_eq "404" "$(st -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/contexts/review/$RID/stores")"

step "T47.53" "Kai (provider) proposes a consultancy to Sam (client)"
CPROP=$(post "$KAI_TOKEN" "$GATEWAY_URL/v1/interactions" \
  "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"consultancy\",\"payload\":{\"client_partner\":\"$SAM_ID\",\"topic\":\"$CONSULT_TOPIC\",\"scope\":\"advisory with a bound crate\"}}")
EID=$(jpath "$CPROP" "['engagement_id']")
echo "$EID" | grep -Eq '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' && pass || fail "no engagement_id: $CPROP"

step "T47.54" "Kai binds store A to the consultancy (public id = engagement id)"
CB=$(post "$KAI_TOKEN" "$REGISTRY_URL/v1/stores/$S1_ID/bindings" "{\"grain\":\"store\",\"context_kind\":\"consultancy\",\"context_id\":\"$EID\"}")
assert_eq "ok" "$(jpath "$CB" "['status']")"

step "T47.55" "Sam (a party to the consultancy) reads the consultancy's store payload → store A present"
CCS=$(get "$SAM_TOKEN" "$REGISTRY_URL/v1/contexts/consultancy/$EID/stores")
assert_eq "True" "$(jpython "$CCS" "any(s['store_id']=='$S1_ID' for s in d['stores'])")"

step "T47.56" "Noor (NOT a party to the consultancy) is silently denied → 404"
assert_eq "404" "$(st -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/contexts/consultancy/$EID/stores")"

# Both sides bring their own crates: the OTHER party (Sam) binds a store from HIS
# OWN workspace to the same review, and Kai (the first party) reads it.
step "T47.57" "Sam creates a store in his own workspace"
SAM_S=$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/$SAM_WS/stores" "{\"name\":\"$SAM_STORE_NAME\"}")
SAM_SID=$(jpath "$SAM_S" "['store_id']")
assert_eq "ok" "$(jpath "$SAM_S" "['status']")"

step "T47.58" "Sam binds HIS store to the review (the other party brings a crate too)"
SB=$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/stores/$SAM_SID/bindings" "{\"grain\":\"store\",\"context_kind\":\"review\",\"context_id\":\"$RID\"}")
assert_eq "ok" "$(jpath "$SB" "['status']")"

step "T47.59" "Kai (the target party) now sees BOTH crates in the review's store payload"
RCS2=$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/contexts/review/$RID/stores")
assert_eq "True" "$(jpython "$RCS2" "any(s['store_id']=='$S1_ID' for s in d['stores']) and any(s['store_id']=='$SAM_SID' for s in d['stores'])")"

step "T47.60" "Sam unbinds his crate from the review (the registry unbind path)"
SB_BINDING=$(jpython "$(get "$SAM_TOKEN" "$REGISTRY_URL/v1/stores/$SAM_SID/bindings")" "next(b['binding_id'] for b in d['bindings'] if b['context_id']=='$RID')")
assert_eq "ok" "$(jpath "$(del "$SAM_TOKEN" "$REGISTRY_URL/v1/bindings/$SB_BINDING")" "['status']")"
step "T47.60b" "  …Kai no longer sees Sam's crate on the review"
RCS3=$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/contexts/review/$RID/stores")
assert_eq "False" "$(jpython "$RCS3" "any(s['name']=='$SAM_STORE_NAME' for s in d['stores'])")"

# ---------------------------------------------------------------------------
# 47L — Package a store WITH A SKILL (ADR-0085): the packaging grain. The bound store's
#       items ship in every YNH bundle that carries the skill, FLAT under
#       skills/<name>/references/ (the bundle-clone assertion lives in ch41, which has the
#       plugin/skill/PAT/git scaffolding). Here: the binding lifecycle + guards — only the
#       store grain packages, the skill must be in the same workspace, the set is owner-
#       private (not enumerable by a non-owner). Step ids start at T47.61 to clear the
#       ADR-0084 review/consultancy section (47K, T47.49–T47.60).
# ---------------------------------------------------------------------------
step "T47.61" "Kai creates a skill in his workspace (for the packaging grain)"
SK=$(post "$KAI_TOKEN" "$REGISTRY_URL/v1/workspaces/$KAI_WS/skills" \
  "{\"name\":\"$SKILL_NAME\",\"body\":\"A packaged skill for the store e2e.\",\"frontmatter\":{\"description\":\"e2e packaging skill\"}}")
SKILL_ID=$(jpath "$SK" "['id']")
assert_nonempty "$SKILL_ID"

step "T47.62" "Kai packages store A with the skill (store-grain, context_kind=skill)"
SB=$(post "$KAI_TOKEN" "$REGISTRY_URL/v1/stores/$S1_ID/bindings" "{\"grain\":\"store\",\"context_kind\":\"skill\",\"context_id\":\"$SKILL_ID\"}")
assert_eq "ok" "$(jpath "$SB" "['status']")"

step "T47.63" "Kai (owner) lists the skill's packaging stores → store A present, with item count"
SG=$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/skills/$SKILL_ID/stores")
assert_eq "True" "$(jpython "$SG" "any(s['store_id']=='$S1_ID' and s.get('item_count',0)>=1 for s in d['stores'])")"
SB_BINDING=$(jpython "$SG" "next(s['binding_id'] for s in d['stores'] if s['store_id']=='$S1_ID')")

step "T47.64" "An item-grain reference to a skill is rejected (only a whole store packages) → 400"
assert_eq "400" "$(st -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"grain\":\"item\",\"item_id\":\"$ITEM_ID\",\"context_kind\":\"skill\",\"context_id\":\"$SKILL_ID\"}" \
  "$REGISTRY_URL/v1/stores/$S1_ID/bindings")"

step "T47.65" "Sam (does NOT own Kai's skill) is silently denied the skill's packaging set → 404"
assert_eq "404" "$(st -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/skills/$SKILL_ID/stores")"

step "T47.66" "Unbinding the packaging clears it → the skill has no packaging stores"
assert_eq "ok" "$(jpath "$(del "$KAI_TOKEN" "$REGISTRY_URL/v1/bindings/$SB_BINDING")" "['status']")"
step "T47.66b" "  …the skill's packaging list is now empty"
SG2=$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/skills/$SKILL_ID/stores")
assert_eq "False" "$(jpython "$SG2" "any(s['store_id']=='$S1_ID' for s in d['stores'])")"

# ---- teardown (leave no residue) -------------------------------------------
cleanup

print_summary
