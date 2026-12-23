#!/usr/bin/env bash
# Collective — the DR restore drill, in ONE command (#312, ADR-0108, B6 gate).
#
# Proves a real disaster recovery end to end: stands up a throwaway box,
# restores the REAL pgBackRest repo onto it using the RELEASE's OWN components,
# brings the stack up (the app services — Caddy and the scanner are drill-disabled;
# see the runbook's fidelity table), then VERIFIES the restore is correct and usable —
# database content, integrity, Keycloak, stack health, and a real member login —
# and writes a receipt. It ALWAYS tears the box down afterward (even on failure /
# Ctrl-C), so it can never leave a billing instance behind. Safe to run by anyone
# who can reach AWS:
#
#   ./infra/prod/restore-drill.sh --local         # the LOCAL proof of the three-layer drill (no AWS)
#   ./infra/prod/restore-drill.sh v0.7.0          # real box: restore this prod tag (EDGE_TAG=<-rc tag>)
#   ./infra/prod/restore-drill.sh --keep          # leave the box up for inspection (you pay)
#   ./infra/prod/restore-drill.sh --from-tree     # use THIS checkout's components (dev the drill)
#   DEPLOY_HOST=<ip> ./infra/prod/restore-drill.sh   # use a box you already stood up
#   ./infra/prod/restore-drill.sh --legacy-single-stack [tag]   # the RETIRED single-stack drill below
#
# It only ever READS prod (SSM boot-secrets + the S3 repo + the release tarball);
# it never writes prod.
#
# NOT to be confused with:
#   - backup-verify.sh : the AUTOMATED, lightweight scratch-restore check that
#     runs on the LIVE box on a schedule (ADR-0108 B6 gate).
#   - restore.sh       : the restore ENGINE this calls on the drill box.
#
# THREE-LAYER BOX (ADR-0163): by default this runs two-channel-drill.sh, the drill of
# the box as it is deployed; --legacy-single-stack keeps the old drill below, and
# --local (no AWS) is the local proof. Knobs below are for the legacy path only.
#
# Env knobs: DEPLOY_USER (deploy), SSH_KEY (~/.ssh/collective_deploy),
#   AWS_REGION (us-east-1), SSM_PREFIX (/collective/prod), DRILL_INSTANCE
#   (t3a.large), LOGIN_REALM (c0), LOGIN_USER / LOGIN_PASS (omit to skip the
#   member-login proof), RECEIPT (path).
set -uo pipefail

# --- ADR-0163 three-layer box: this command now drills THAT topology ---------
# The box runs shared infra + a prod channel + an edge channel (compose.infra.yml
# + compose.channel.yml per channel, /etc/collective/{infra,prod,edge}.env), with
# Keycloak in its own database. The drill of that shape is two-channel-drill.sh
# (restore -> restore-transform.sh -> infra -> both channels -> a real login on
# each, with the keycloak-DB false-pass guard). So by DEFAULT this script hands
# over to it, passing every flag and the tag through, and mapping the old knobs:
#   --from-tree -> FROM_TREE=1      (--keep, --local, --negative pass straight on)
#   <tag>       -> PROD_TAG         (the edge tag is EDGE_TAG, an -rc tag)
# The old single-stack drill below (one compose.yml, /etc/collective/env) is kept
# ONLY behind --legacy-single-stack, to drill a pre-cutover release tag. It does
# NOT prove the live box's shape; never use it as the DR readiness gate (#604).
LEGACY=0; _fwd=()
for a in "$@"; do
  case "$a" in
    --legacy-single-stack) LEGACY=1 ;;
    --from-tree) export FROM_TREE=1 ;;
    *) _fwd+=("$a") ;;
  esac
done
if [ "$LEGACY" = 0 ]; then
  exec "$(cd "$(dirname "$0")" && pwd)/two-channel-drill.sh" ${_fwd[@]+"${_fwd[@]}"}
fi
set -- ${_fwd[@]+"${_fwd[@]}"}
echo "restore-drill.sh --legacy-single-stack: drilling the RETIRED single-stack shape, not the live three-layer box" >&2

KEEP=0; FROM_TREE=0; POS=""
for a in "$@"; do
  case "$a" in
    --keep) KEEP=1 ;;
    --from-tree) FROM_TREE=1 ;;
    -h|--help) sed -n '2,40p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    -*) echo "unknown flag: $a" >&2; exit 2 ;;
    *) POS="$a" ;;
  esac
done

DUSER="${DEPLOY_USER:-deploy}"
KEY="${SSH_KEY:-$HOME/.ssh/collective_deploy}"
REGION="${AWS_REGION:-us-east-1}"
PREFIX="${SSM_PREFIX:-/collective/prod}"
LOGIN_REALM="${LOGIN_REALM:-c0}"
# Default to a demo persona seeded into c0 (ADR-0112); its password is in SSM as
# DEMO_<NAME>_PASSWORD, so the login proof needs no password on the command line.
LOGIN_USER="${LOGIN_USER:-kai}"
LOGIN_PASS="${LOGIN_PASS:-}"
RECEIPT="${RECEIPT:-$PWD/restore-drill-receipt.md}"
HERE="$(cd "$(dirname "$0")" && pwd)"
DRILL="$HERE/../terraform/drill.sh"
TF_DIR="$HERE/../terraform/providers/aws"
REPO="eyelock/collective"

say()  { printf '\n\033[1m==> %s\033[0m\n' "$*"; }
warn() { printf '\033[1;33m%s\033[0m\n' "$*"; }
die()  { printf '\n\033[1;31mDRILL FAILED: %s\033[0m\n' "$*" >&2; exit 1; }
sshb() { ssh -i "$KEY" -o StrictHostKeyChecking=accept-new "$DUSER@$HOST" "$@"; }
scpb() { scp -i "$KEY" -o StrictHostKeyChecking=accept-new "$@"; }
ssm()  { aws ssm get-parameter --region "$REGION" --name "$PREFIX/$1" --with-decryption --query Parameter.Value --output text; }

# Verification bookkeeping.
FAILS=0; declare -a ROWS
pass() { printf '  \033[32m✓\033[0m %s\n' "$1"; ROWS+=("- [x] $1"); }
fail() { printf '  \033[31m✗ FAIL\033[0m %s\n' "$1"; ROWS+=("- [ ] **FAIL:** $1"); FAILS=$((FAILS+1)); }
note() { printf '    %s\n' "$1"; ROWS+=("  - $1"); }

# --- box lifecycle: provision unless given one; ALWAYS clean up what we made ---
HOST="${DEPLOY_HOST:-}"
EXTERNAL_HOST=0; [ -n "$HOST" ] && EXTERNAL_HOST=1
PROVISIONED=0
FINAL=""   # the verdict; cleanup() prints it LAST so it is never buried under teardown output
cleanup() {
  local rc=$?
  if [ "$EXTERNAL_HOST" = 1 ] || [ "$PROVISIONED" != 1 ]; then :
  elif [ "$KEEP" = 1 ]; then
    warn "--keep: box $HOST LEFT UP and BILLING. Destroy it with: $DRILL aws --destroy-only"
  else
    say "teardown — destroying the drill box"
    local tlog; tlog=$(mktemp -t drill-teardown.XXXXXX)
    if AWS_DEFAULT_REGION="$REGION" "$DRILL" aws --destroy-only >"$tlog" 2>&1; then
      grep -q 'no live' "$tlog" && echo "  box destroyed — zero residue" || echo "  box destroyed"
    else
      warn "  TEARDOWN FAILED — destroy by hand NOW: $DRILL aws --destroy-only   (log: $tlog)"
    fi
  fi
  # The verdict — LAST line, always.
  printf '\n\033[1m════════════════════════════════════════════════\033[0m\n'
  if [ -n "$FINAL" ]; then printf '  %s\n' "$FINAL"
  elif [ "$rc" = 0 ]; then printf '  \033[1;32m✓ DRILL PASSED\033[0m\n'
  else printf '  \033[1;31m✗ DRILL FAILED — did not complete (see the error above)\033[0m\n'; fi
  printf '\033[1m════════════════════════════════════════════════\033[0m\n'
  exit "$rc"
}
trap cleanup EXIT

# --- resolve the tag --------------------------------------------------------
TAG="$POS"
[ -n "$TAG" ] || { TAG="$(ssm DESIRED_VERSION)" || die "no tag given and cannot read DESIRED_VERSION"; }
[ -n "$TAG" ] || die "empty tag"
say "DR restore drill — tag $TAG, region $REGION"

# --- 0. provision -----------------------------------------------------------
if [ "$EXTERNAL_HOST" = 1 ]; then
  say "0/7  using existing box $HOST (will NOT tear it down)"
else
  say "0/7  provision a throwaway drill box"
  AWS_DEFAULT_REGION="$REGION" DRILL_INSTANCE="${DRILL_INSTANCE:-t3a.large}" "$DRILL" aws --keep || die "provisioning failed"
  PROVISIONED=1
  HOST="$(cd "$TF_DIR" && tofu output -raw public_ip 2>/dev/null)" || die "could not read box IP"
  [ -n "$HOST" ] || die "box IP empty"
  printf '  box up at %s\n' "$HOST"
fi

# --- 1. secrets from SSM ----------------------------------------------------
say "1/7  fetch backup + boot secrets from SSM"
CIPHER=$(ssm PGBACKREST_REPO1_CIPHER_PASS) || die "cannot read cipher pass"
BUCKET=$(ssm PGBACKREST_REPO1_S3_BUCKET)   || die "cannot read bucket"
ROOTKEY=$(ssm COLLECTIVE_ROOT_KEY)         || die "cannot read root key"
PGPASS=$(ssm POSTGRES_PASSWORD)            || die "cannot read postgres password"
KCPASS=$(ssm KEYCLOAK_ADMIN_PASSWORD)      || die "cannot read keycloak admin password"
GHCR=$(ssm GHCR_TOKEN 2>/dev/null || true)   # read:packages PAT for pulling private release images
[ -n "$CIPHER" ] && [ -n "$BUCKET" ] && [ -n "$ROOTKEY" ] || die "an SSM secret came back empty"
printf '  bucket=%s  cipher=%s…  rootkey=%s…\n' "$BUCKET" "${CIPHER:0:6}" "${ROOTKEY:0:6}"
# Login-proof password: from SSM (DEMO_<USER>_PASSWORD) unless one was given.
if [ -z "$LOGIN_PASS" ] && [ -n "$LOGIN_USER" ]; then
  LOGIN_PASS=$(ssm "DEMO_$(printf '%s' "$LOGIN_USER" | tr '[:lower:]' '[:upper:]')_PASSWORD" 2>/dev/null || true)
  if [ -n "$LOGIN_PASS" ]; then printf '  login proof: %s (password from SSM)\n' "$LOGIN_USER"
  else warn "  no SSM password for '$LOGIN_USER' — login proof will be skipped (set LOGIN_PASS, or LOGIN_USER to a seeded persona)"; fi
fi

# --- 2. stage the components (the RELEASE's own, unless --from-tree) ---------
if [ "$FROM_TREE" = 1 ]; then
  warn "2/7  --from-tree: staging THIS checkout's infra/prod (developing the drill, NOT a faithful release test)"
  SRC="$HERE"
else
  say "2/7  fetch the RELEASE components for $TAG (as a real recovery does)"
  TOKEN=$(ssm GITHUB_DEPLOY_TOKEN) || die "cannot read GITHUB_DEPLOY_TOKEN (needed to fetch the $TAG release tarball)"
  W=$(mktemp -d); trap 'rm -rf "$W"' RETURN 2>/dev/null || true
  curl -fsSL -H "Authorization: Bearer $TOKEN" -H "Accept: application/vnd.github.v3.tarball" \
    "https://api.github.com/repos/$REPO/tarball/$TAG" -o "$W/rel.tgz" || die "release tarball fetch failed for $TAG"
  mkdir -p "$W/x"; tar -xzf "$W/rel.tgz" -C "$W/x"
  SRC="$W/x/$(ls "$W/x")/infra/prod"
  [ -f "$SRC/restore.sh" ] || die "release $TAG has no infra/prod/restore.sh — wrong tag?"
  printf '  using released components from %s\n' "$TAG"
fi

say "     ship to $HOST:/opt/collective"
sshb "sudo mkdir -p /opt/collective && sudo chown -R $DUSER:$DUSER /opt/collective" || die "cannot prep /opt/collective"
scpb "$SRC/compose.yml" "$SRC/compose.drill.yml" "$SRC/compose.realm-prod.yml" "$SRC/deploy.sh" "$SRC/restore.sh" "$SRC/ensure-data-volumes.sh" "$DUSER@$HOST:/opt/collective/" || die "scp components failed"
# The drill imports NO realm files: the real realms ride postgres-data and come
# back with the restore, so Keycloak's --import-realm against an EMPTY dir is a
# no-op. (The committed keycloak/ holds only realm-template-prod.json, which has
# ${} placeholders — invalid JSON — and the rendered realms live in a gitignored
# keycloak/import/ subdir generated at deploy time. Shipping either would crash
# Keycloak, so we ship neither.)
sshb "mkdir -p /opt/collective/keycloak" || die "cannot make keycloak import dir"
sshb 'chmod +x /opt/collective/*.sh'

# --- 3. env + signing key ---------------------------------------------------
say "3/7  assemble /etc/collective/{env,signing.pem}"
sshb 'sudo mkdir -p /etc/collective && sudo openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out /etc/collective/collective-signing.pem 2>/dev/null && sudo chmod 600 /etc/collective/collective-signing.pem' || die "signing key gen failed"
# Drop the template's placeholder lines and append the real values — env files
# take values LITERALLY, so no escaping (unlike sed, which mangles &/#/\ in secrets).
ENV_RENDERED=$(grep -vE '^(POSTGRES_PASSWORD|KEYCLOAK_ADMIN_PASSWORD|COLLECTIVE_ROOT_KEY|PGBACKREST_REPO1_S3_BUCKET|PGBACKREST_REPO1_CIPHER_PASS|DATABASE_URL)=' "$SRC/env.drill.example")
ENV_RENDERED+=$'\n\n# --- filled by restore-drill.sh from SSM (values used literally) ---'
ENV_RENDERED+=$'\n'"POSTGRES_PASSWORD=$PGPASS"
ENV_RENDERED+=$'\n'"KEYCLOAK_ADMIN_PASSWORD=$KCPASS"
ENV_RENDERED+=$'\n'"COLLECTIVE_ROOT_KEY=$ROOTKEY"
ENV_RENDERED+=$'\n'"PGBACKREST_REPO1_S3_BUCKET=$BUCKET"
ENV_RENDERED+=$'\n'"PGBACKREST_REPO1_CIPHER_PASS=$CIPHER"
ENV_RENDERED+=$'\n'"DATABASE_URL=postgres://collective:$PGPASS@postgres:5432/collective?sslmode=disable"
# A value-level CHANGE_ME left over (ignore comments) means this release's env
# template needs inputs the drill can't supply (e.g. a pre-hardening release that
# expects static S3 keys) — a real, faithful "this release isn't drillable" signal.
if grep -vE '^[[:space:]]*#' <<<"$ENV_RENDERED" | grep -q 'CHANGE_ME'; then
  die "env still has a CHANGE_ME value — this release's env.drill.example needs inputs the drill doesn't provide (use a release that has the drill hardening, or --from-tree)"
fi
printf '%s\n' "$ENV_RENDERED" | sshb 'sudo tee /etc/collective/env >/dev/null && sudo chmod 600 /etc/collective/env' || die "env write failed"
# Run a command ON the box as root with the drill env exported. The signing PEM
# is root-600, so it MUST be cat'd under sudo (an unprivileged `$(cat)` reads
# empty → compose's :? guard fires). Hence `sudo bash -c`, not `sudo env
# VAR="$(cat)"`. NB: the command in $1 must not contain single quotes.
rbox() { sshb "sudo bash -c 'cd /opt/collective; export COLLECTIVE_SIGNING_KEY_PEM=\"\$(cat /etc/collective/collective-signing.pem)\"; export COLLECTIVE_COMPOSE_OVERLAY=/opt/collective/compose.drill.yml COLLECTIVE_ENV_FILE=/etc/collective/env COLLECTIVE_PROD_DIR=/opt/collective; $1'"; }
DCC="docker compose -f compose.yml -f compose.drill.yml --env-file /etc/collective/env"
q()  { printf '%s' "$1" | rbox "$DCC exec -T postgres psql -U collective -d collective -tA" 2>/dev/null | tr -d '[:space:]'; }
qs() { printf '%s' "$1" | rbox "$DCC exec -T postgres psql -U collective -d collective -tA" 2>/dev/null; }

# --- 3b. GHCR login (release images are private; the drill box's role can't read
# SSM, so deploy.sh's own login would silently skip — do it here as root) -------
if [ -n "$GHCR" ]; then
  say "3b/7  docker login ghcr.io (private release images)"
  printf '%s' "$GHCR" | sshb "sudo docker login ghcr.io -u x-access-token --password-stdin" >/dev/null 2>&1 \
    && echo "  authenticated to ghcr.io" || die "docker login ghcr.io failed (bad GHCR_TOKEN?)"
else
  warn "3b/7  no GHCR_TOKEN in SSM — private image pulls will fail (unauthorized)"
fi

# --- 4. restore -------------------------------------------------------------
say "4/7  restore the database from the REAL repo (tag $TAG)"
RLOG=$(mktemp -t restore-drill.XXXXXX)
rbox "RESTORE_SKIP_ARCHIVE_CHECK=1 ./restore.sh $TAG --yes" 2>&1 | tee "$RLOG"
grep -qiE 'restore.*complete|verification|schema version|partners' "$RLOG" || die "restore.sh did not reach its verify step — see $RLOG"

# --- 5. bring the stack up --------------------------------------------------
say "5/7  bring the stack up — app services only; Caddy + scanner are drill-disabled (deploy.sh $TAG)"
say "     deploy.sh's live output streams below (image pull → migrate → health poll). Several"
say "     minutes of 'waiting on: <services>' is NORMAL — it is polling each to healthy, not stuck."
# Stream deploy.sh live (do NOT buffer through tail — that hides all progress until it exits,
# which reads as a hang during the multi-minute health poll). pipefail still surfaces its failure.
if ! rbox "./deploy.sh $TAG" 2>&1; then
  warn "  deploy failed — capturing diagnostics from the box before teardown:"
  echo "  ---- docker compose ps ----"
  rbox "$DCC ps" 2>&1 | sed 's/^/    /' | tail -25 || true
  for svc in gateway registry keycloak meter notifier web concierge; do
    echo "  ---- $svc logs (tail 30) ----"
    rbox "$DCC logs --tail=30 --no-color $svc" 2>&1 | sed 's/^/    /' | tail -32 || true
  done
  die "deploy.sh failed (ps + service logs above)"
fi

# --- 6. VERIFY (the point of the whole exercise) ----------------------------
say "6/7  verify the restore is correct + usable"

# A. Database content + integrity
SCHEMA=$(q "SELECT max(version_id) FROM goose_db_version")
[ -n "$SCHEMA" ] && [ "$SCHEMA" != 0 ] && pass "schema present (goose version $SCHEMA)" || fail "goose_db_version missing/empty"
for t in collectives partners agents workspaces interactions skills usage_aggregates notifications; do
  c=$(q "SELECT count(*) FROM $t"); note "$t: ${c:-QUERY-ERROR} rows"
done
P=$(q "SELECT count(*) FROM partners"); { [ -n "$P" ] && [ "$P" -gt 0 ]; } && pass "partners restored ($P)" || fail "partners empty/unqueryable"
LATEST=$(q "SELECT COALESCE(max(created_at)::text,'none') FROM interactions"); note "latest interaction: $LATEST"
ORPH=$(q "SELECT count(*) FROM interactions i LEFT JOIN collectives c ON c.id=i.collective_id WHERE c.id IS NULL")
[ "${ORPH:-1}" = 0 ] && pass "no orphaned interactions (tenant net intact)" || fail "orphaned interactions: ${ORPH:-unqueryable}"

# B. Keycloak (rode back in postgres-data, keycloak schema — ADR-0123)
REALMS=$(qs "SELECT string_agg(name,',') FROM keycloak.realm" | tr -d '[:space:]'); note "keycloak realms: ${REALMS:-none}"
grep -q "\b$LOGIN_REALM\b" <<<",${REALMS:-}," 2>/dev/null || grep -q "$LOGIN_REALM" <<<"${REALMS:-}" \
  && pass "realm '$LOGIN_REALM' present" || fail "realm '$LOGIN_REALM' missing"
KU=$(q "SELECT count(*) FROM keycloak.user_entity"); { [ -n "$KU" ] && [ "$KU" -gt 0 ]; } && pass "keycloak users restored ($KU)" || fail "keycloak users empty/unqueryable"
CL=$(q "SELECT count(*) FROM keycloak.client WHERE client_id='collective-platform'"); [ "${CL:-0}" -gt 0 ] && pass "collective-platform client present" || fail "collective-platform client missing"

# C. Stack health (--format json avoids single quotes so it's rbox-safe)
PS=$(rbox "$DCC ps --format json" 2>/dev/null)
BAD=$(printf '%s' "$PS" | python3 -c '
import sys, json
raw = sys.stdin.read().strip()
objs = []
if raw:
    try:
        objs = json.loads(raw)
    except Exception:
        for line in raw.splitlines():
            line = line.strip()
            if line:
                try: objs.append(json.loads(line))
                except Exception: pass
if isinstance(objs, dict): objs = [objs]
skip = {"pgbackrest"}  # read-only repo role BY DESIGN: cannot archive, never healthy; non-fatal (ADR-0108)
bad = set()
for o in objs:
    svc = o.get("Service") or o.get("Name") or "?"
    if svc in skip:
        continue
    if o.get("State") != "running" or (o.get("Health") not in ("", "healthy")):
        bad.add(svc)
print(",".join(sorted(bad)))' 2>/dev/null)
{ [ -n "$PS" ] && [ -z "$BAD" ]; } && pass "all started services running/healthy (Caddy + scanner drill-disabled; pgbackrest read-only, excluded)" || fail "not healthy/empty: ${BAD:-no ps output}"
JWKS=$(sshb "curl -s -o /dev/null -w '%{http_code}' http://localhost:7100/v1/.well-known/jwks.json")
[ "$JWKS" = 200 ] && pass "gateway JWKS reachable (200)" || fail "gateway JWKS returned $JWKS"

# D. Functional: a real member logs in on the restored data, sees their data
if [ -n "$LOGIN_USER" ] && [ -n "$LOGIN_PASS" ]; then
  # /auth context-root: base compose sets KC_HTTP_RELATIVE_PATH=/auth, so Keycloak
  # serves every realm endpoint under /auth (proven: /auth/realms/c0/.../token mints
  # a token, /realms/... 404s). This must match, or the login proof 404s falsely.
  TJ=$(sshb "curl -s -X POST http://localhost:8080/auth/realms/$LOGIN_REALM/protocol/openid-connect/token -H 'Content-Type: application/x-www-form-urlencoded' -d 'grant_type=password&client_id=collective-platform&username=$LOGIN_USER&password=$LOGIN_PASS'")
  ACCESS=$(printf '%s' "$TJ" | python3 -c 'import json,sys;print(json.load(sys.stdin).get("access_token",""))' 2>/dev/null || true)
  [ -n "$ACCESS" ] && pass "member login $LOGIN_USER@$LOGIN_REALM (token minted)" || fail "member login failed: $(printf '%s' "$TJ" | head -c 160)"
  if [ -n "$ACCESS" ]; then
    DC_CODE=$(sshb "curl -s -o /dev/null -w '%{http_code}' -H 'Authorization: Bearer $ACCESS' http://localhost:7200/v1/concierge/discover")
    [ "$DC_CODE" = 200 ] && pass "restored token validates end-to-end (/v1/concierge/discover 200)" || fail "/v1/concierge/discover returned $DC_CODE"
  fi
else
  note "member-login proof SKIPPED (set LOGIN_USER/LOGIN_PASS to a real $LOGIN_REALM member)"
fi

# --- 7. receipt + verdict ---------------------------------------------------
say "7/7  receipt → $RECEIPT"
VERDICT=$([ "$FAILS" = 0 ] && echo "GREEN — B6 satisfied" || echo "RED — $FAILS check(s) failed")
{
  echo "## Restore drill receipt — $VERDICT"
  echo
  echo "- Tag: $TAG   ·   Source: s3://$BUCKET/pgbackrest   ·   Box: $HOST (destroyed at end)"
  echo "- Components: $([ "$FROM_TREE" = 1 ] && echo 'working tree (--from-tree, NOT a release test)' || echo "release $TAG")"
  echo
  echo "### Checks"
  printf '%s\n' "${ROWS[@]}"
  echo
  echo "Full restore.sh log: $RLOG"
} > "$RECEIPT"

if [ "$FAILS" = 0 ]; then FINAL="$(printf '\033[1;32m✓ DRILL PASSED\033[0m — %s · receipt: %s' "$VERDICT" "$RECEIPT")"
else FINAL="$(printf '\033[1;31m✗ DRILL FAILED\033[0m — %s · receipt: %s' "$VERDICT" "$RECEIPT")"; fi
[ "$FAILS" = 0 ]   # exit code drives the trap's rc
