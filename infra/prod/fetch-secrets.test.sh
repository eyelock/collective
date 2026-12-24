#!/usr/bin/env bash
# Offline tests for fetch-secrets.sh (ADR-0101). No AWS required: the ssm path is
# exercised with a MOCK `aws` on PATH that emits canned parameter JSON, so the
# parsing/file-writing logic is proven without an account. Run: ./fetch-secrets.test.sh
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
SHIM="$HERE/fetch-secrets.sh"
PASS=0; FAIL=0
ok()   { printf '  ok   %s\n' "$*"; PASS=$((PASS+1)); }
bad()  { printf '  FAIL %s\n' "$*" >&2; FAIL=$((FAIL+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1 — assertion failed: $2"; fi; }

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

# --- mock aws: dispatches on the SSM subcommand -------------------------------
MOCKBIN="$WORK/bin"; mkdir -p "$MOCKBIN"
cat > "$MOCKBIN/aws" <<'MOCK'
#!/usr/bin/env bash
# Minimal SSM mock for the two shapes fetch-secrets.sh calls.
set -euo pipefail
sub="${2:-}"
case "$sub" in
  get-parameters-by-path)
    cat <<'JSON'
{ "Parameters": [
  { "Name": "/collective/prod/COLLECTIVE_ROOT_KEY", "Value": "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff" },
  { "Name": "/collective/prod/POSTGRES_PASSWORD", "Value": "s3cr3t-with=equals-and spaces" },
  { "Name": "/collective/prod/DATABASE_URL", "Value": "postgres://collective:s3cr3t@postgres:5432/collective?sslmode=require" },
  { "Name": "/collective/prod/COLLECTIVE_SIGNING_KEY_PEM", "Value": "-----BEGIN PRIVATE KEY-----\nLINE1\nLINE2\n-----END PRIVATE KEY-----" },
  { "Name": "/collective/prod/KEYCLOAK_ADMIN_PASSWORD", "Value": "kc-admin-pass" },
  { "Name": "/collective/prod/COLLECTIVE_PROVISIONER_SECRET", "Value": "prov-sec" },
  { "Name": "/collective/prod/ANTHROPIC_API_KEY", "Value": "sk-ant-test" },
  { "Name": "/collective/prod/DESIRED_VERSION", "Value": "v9.9.9" },
  { "Name": "/collective/prod/PGBACKREST_REPO1_S3_BUCKET", "Value": "bucket-x" },
  { "Name": "/collective/prod/PGBACKREST_REPO1_CIPHER_PASS", "Value": "cipher-y" },
  { "Name": "/collective/prod/DEMO_KAI_PASSWORD", "Value": "kai-pass" },
  { "Name": "/collective/prod/ALERT_TOPIC_ARN", "Value": "arn:aws:sns:us-east-1:1:ops" },
  { "Name": "/collective/prod/RELEASE_ANNOUNCE_TOKEN", "Value": "announce-tok-prod" }
] }
JSON
    ;;
  get-parameter)
    # --query Parameter.Value --output text → multi-line value with real newlines.
    printf '%s\n' "-----BEGIN PRIVATE KEY-----"
    printf '%s\n' "LINE1"
    printf '%s\n' "LINE2"
    printf '%s\n' "-----END PRIVATE KEY-----"
    ;;
  *) echo "mock aws: unexpected subcommand: $*" >&2; exit 2 ;;
esac
MOCK
chmod +x "$MOCKBIN/aws"

# =============================================================================
echo "== file mode =="
ENVF="$WORK/env"; PEMF="$WORK/pem"

# 1. missing env-file aborts non-zero
set +e
SECRET_SOURCE=file ENV_FILE="$ENVF" PEM_FILE="$PEMF" "$SHIM" >/dev/null 2>&1
rc=$?
set -e
check "file mode: missing env-file aborts non-zero" "[ $rc -ne 0 ]"

# 2. present env-file succeeds and is chmodded 600
printf 'FOO=bar\n' > "$ENVF"; chmod 644 "$ENVF"
set +e
SECRET_SOURCE=file ENV_FILE="$ENVF" PEM_FILE="$PEMF" "$SHIM" >/dev/null 2>&1
rc=$?
set -e
check "file mode: present env-file succeeds" "[ $rc -eq 0 ]"
mode="$(stat -c '%a' "$ENVF" 2>/dev/null || stat -f '%Lp' "$ENVF")"
check "file mode: env-file tightened to 600" "[ \"$mode\" = 600 ]"

# =============================================================================
echo "== ssm mode (mock aws) =="
ENVF="$WORK/env2"; PEMF="$WORK/pem2"
set +e
PATH="$MOCKBIN:$PATH" SECRET_SOURCE=ssm AWS_REGION=us-east-1 \
  ENV_FILE="$ENVF" PEM_FILE="$PEMF" SSM_PREFIX="/collective/prod" \
  "$SHIM" >/dev/null 2>&1
rc=$?
set -e
check "ssm mode: exits 0" "[ $rc -eq 0 ]"
check "ssm mode: env-file written" "[ -f \"$ENVF\" ]"
check "ssm mode: env-file is 600" "[ \"\$(stat -c '%a' \"$ENVF\" 2>/dev/null || stat -f '%Lp' \"$ENVF\")\" = 600 ]"
check "ssm mode: ROOT_KEY landed in env-file" "grep -q '^COLLECTIVE_ROOT_KEY=00112233' \"$ENVF\""
check "ssm mode: value with = and spaces preserved" "grep -qF 'POSTGRES_PASSWORD=s3cr3t-with=equals-and spaces' \"$ENVF\""
check "ssm mode: DATABASE_URL sslmode=require preserved" "grep -qF 'sslmode=require' \"$ENVF\""
check "ssm mode: PEM is NOT in the env-file" "! grep -q 'COLLECTIVE_SIGNING_KEY_PEM' \"$ENVF\""
check "ssm mode: PEM key-file written" "[ -f \"$PEMF\" ]"
check "ssm mode: PEM key-file is 600" "[ \"\$(stat -c '%a' \"$PEMF\" 2>/dev/null || stat -f '%Lp' \"$PEMF\")\" = 600 ]"
check "ssm mode: PEM is multi-line (4 lines)" "[ \"\$(wc -l < \"$PEMF\")\" -eq 4 ]"
check "ssm mode: PEM has real BEGIN/END markers" "grep -q '^-----BEGIN PRIVATE KEY-----$' \"$PEMF\" && grep -q '^-----END PRIVATE KEY-----$' \"$PEMF\""

# =============================================================================
echo "== ssm mode, split layout (ADR-0163 #519) =="
EDIR="$WORK/etc"; PEMF="$WORK/pem3"
set +e
PATH="$MOCKBIN:$PATH" SECRET_SOURCE=ssm ENV_LAYOUT=split AWS_REGION=us-east-1 \
  ENV_DIR="$EDIR" PEM_FILE="$PEMF" SSM_PREFIX="/collective/prod" \
  INSTALLATION_DOMAIN=example.test CADDY_ACME_EMAIL=ops@example.test \
  "$SHIM" >/dev/null 2>&1
rc=$?
set -e
check "split: exits 0" "[ $rc -eq 0 ]"
for f in env infra.env prod.env edge.env; do
  check "split: $f written 600" "[ \"\$(stat -c '%a' \"$EDIR/$f\" 2>/dev/null || stat -f '%Lp' \"$EDIR/$f\")\" = 600 ]"
done
check "split: box env has domain"            "grep -q '^INSTALLATION_DOMAIN=example.test' \"$EDIR/env\""
check "split: box env has demo password"     "grep -q '^DEMO_KAI_PASSWORD=kai-pass' \"$EDIR/env\""
check "split: infra.env has PGBACKREST keys" "grep -q '^PGBACKREST_REPO1_S3_BUCKET=bucket-x' \"$EDIR/infra.env\" && grep -q '^PGBACKREST_REPO1_CIPHER_PASS=cipher-y' \"$EDIR/infra.env\""
check "split: infra.env pins the image tag"  "grep -q '^COLLECTIVE_IMAGE_TAG=v9.9.9' \"$EDIR/infra.env\""
check "split: infra.env names the box overlay" "grep -q 'compose.infra.box.yml' \"$EDIR/infra.env\""
check "split: prod.env DB is collective_prod"  "grep -qF 'DATABASE_URL=postgres://collective:s3cr3t-with=equals-and spaces@postgres:5432/collective_prod?sslmode=disable' \"$EDIR/prod.env\""
check "split: edge.env DB is collective_edge"  "grep -q '5432/collective_edge?sslmode=disable' \"$EDIR/edge.env\""
check "split: prod PRIMARY_SLUG=c1"          "grep -q '^PRIMARY_SLUG=c1' \"$EDIR/prod.env\""
check "split: edge PRIMARY_SLUG=c0"          "grep -q '^PRIMARY_SLUG=c0' \"$EDIR/edge.env\""
check "split: channel files carry required operator secrets" "grep -q '^COLLECTIVE_PROVISIONER_SECRET=prov-sec' \"$EDIR/prod.env\" && grep -q '^COLLECTIVE_ROOT_KEY=00112233' \"$EDIR/edge.env\""
check "split: DEMO_* in edge.env only"       "grep -q '^DEMO_KAI_PASSWORD=kai-pass' \"$EDIR/edge.env\" && ! grep -q '^DEMO_KAI_PASSWORD' \"$EDIR/prod.env\""
check "split: ALERT_TOPIC_ARN in channel env (deploy.sh page())" "grep -q '^ALERT_TOPIC_ARN=arn:aws:sns' \"$EDIR/prod.env\""
check "split: ANTHROPIC_MODEL defaults when absent in SSM" "grep -q '^ANTHROPIC_MODEL=claude-sonnet-4-6' \"$EDIR/prod.env\""
check "split: RELEASE_ANNOUNCE_TOKEN lands in prod.env" "grep -q '^RELEASE_ANNOUNCE_TOKEN=announce-tok-prod' \"$EDIR/prod.env\""
check "split: RELEASE_ANNOUNCE_TOKEN absent (empty) in edge.env when no edge token in SSM" "grep -q '^RELEASE_ANNOUNCE_TOKEN=$' \"$EDIR/edge.env\""
check "split: PEM key-file written"          "grep -q '^-----BEGIN PRIVATE KEY-----$' \"$PEMF\""
check "split: PEM not inside any env-file"   "! grep -rq 'BEGIN PRIVATE KEY' \"$EDIR\""

# missing required input dies
set +e
PATH="$MOCKBIN:$PATH" SECRET_SOURCE=ssm ENV_LAYOUT=split AWS_REGION=us-east-1 \
  ENV_DIR="$WORK/etc2" PEM_FILE="$WORK/pem4" CADDY_ACME_EMAIL=ops@example.test \
  "$SHIM" >/dev/null 2>&1
rc=$?
set -e
check "split: missing INSTALLATION_DOMAIN aborts non-zero" "[ $rc -ne 0 ]"

check "split: nothing opt-in appears without its parameters" \
  "! grep -rqE '^(MIGRATE_DATABASE_URL|CHANNEL_NETWORKS?|KC_DB_|(PROD|EDGE|KEYCLOAK)_DB_)' \"$EDIR\""
check "split: no edge PEM without its parameter" "[ ! -e \"$WORK/pem3.edge.pem\" ]"

echo "== split layout, separate roles, networks and edge keys =="
# The same mock plus the optional parameters.
OPTBIN="$WORK/optbin"; mkdir -p "$OPTBIN"
extra=""
for kv in DB_ROLES=split CHANNEL_NETWORKS=split PROD_DB_PASSWORD=prod-app PROD_DB_OWNER_PASSWORD=prod-own \
          EDGE_DB_PASSWORD=edge-app EDGE_DB_OWNER_PASSWORD=edge-own KEYCLOAK_DB_PASSWORD=kc-db \
          EDGE_COLLECTIVE_ROOT_KEY=ffeeddcc EDGE_COLLECTIVE_SIGNING_KEY_PEM=edge-pem; do
  extra+="  { \"Name\": \"/collective/prod/${kv%%=*}\", \"Value\": \"${kv#*=}\" },"$'\n'
done
EXTRA="$extra" awk '/"Parameters": \[/ { print; printf "%s", ENVIRON["EXTRA"]; next } { print }' \
  "$MOCKBIN/aws" > "$OPTBIN/aws"
chmod +x "$OPTBIN/aws"
ODIR="$WORK/etc-opt"
run_opt() {
  PATH="$1:$PATH" SECRET_SOURCE=ssm ENV_LAYOUT=split AWS_REGION=us-east-1 \
    ENV_DIR="$ODIR" PEM_FILE="$WORK/opt.pem" SSM_PREFIX="/collective/prod" \
    INSTALLATION_DOMAIN=example.test CADDY_ACME_EMAIL=ops@example.test \
    "$SHIM" >/dev/null 2>&1
}
set +e; run_opt "$OPTBIN"; rc=$?; set -e
check "opt-in: exits 0" "[ $rc -eq 0 ]"
for ch in prod edge; do
  check "opt-in: $ch services log in as the app role" \
    "grep -qx 'DATABASE_URL=postgres://collective_${ch}_app:$ch-app@postgres:5432/collective_$ch?sslmode=disable' \"$ODIR/$ch.env\""
  check "opt-in: $ch migrate logs in as the owner role" \
    "grep -qx 'MIGRATE_DATABASE_URL=postgres://collective_${ch}_owner:$ch-own@postgres:5432/collective_$ch?sslmode=disable' \"$ODIR/$ch.env\""
  check "opt-in: $ch is on its own network" "grep -qx 'CHANNEL_NETWORK=collective-$ch-net' \"$ODIR/$ch.env\""
done
check "opt-in: Keycloak has its own role" \
  "grep -qx 'KC_DB_USERNAME=keycloak_app' \"$ODIR/infra.env\" && grep -qx 'KC_DB_PASSWORD=kc-db' \"$ODIR/infra.env\""
check "opt-in: infra.env turns the channel networks on" "grep -qx 'CHANNEL_NETWORKS=split' \"$ODIR/infra.env\""
check "opt-in: edge has its own root key" "grep -qx 'COLLECTIVE_ROOT_KEY=ffeeddcc' \"$ODIR/edge.env\""
check "opt-in: prod keeps the root key" "grep -q '^COLLECTIVE_ROOT_KEY=00112233' \"$ODIR/prod.env\""
check "opt-in: edge PEM written beside the shared one" "[ -f \"$WORK/opt.edge.pem\" ]"
set +e; run_opt "$MOCKBIN"; rc=$?; set -e
check "opt-in removed: the edge PEM goes with its parameter" "[ $rc -eq 0 ] && [ ! -e \"$WORK/opt.edge.pem\" ]"
# DB_ROLES without the passwords must not write anything.
grep -v 'EDGE_DB_PASSWORD' "$OPTBIN/aws" > "$OPTBIN/aws.partial"; mv "$OPTBIN/aws.partial" "$OPTBIN/aws"; chmod +x "$OPTBIN/aws"
ODIR="$WORK/etc-partial"
set +e; run_opt "$OPTBIN"; rc=$?; set -e
check "opt-in: DB_ROLES with a password missing aborts before writing" "[ $rc -ne 0 ] && [ ! -e \"$ODIR/prod.env\" ]"

echo "== file mode, split layout =="
set +e
SECRET_SOURCE=file ENV_LAYOUT=split ENV_DIR="$WORK/etc3" PEM_FILE="$WORK/pem5" "$SHIM" >/dev/null 2>&1
rc=$?
set -e
check "split file mode: missing files abort non-zero" "[ $rc -ne 0 ]"
set +e
SECRET_SOURCE=file ENV_LAYOUT=split ENV_DIR="$EDIR" PEM_FILE="$PEMF" "$SHIM" >/dev/null 2>&1
rc=$?
set -e
check "split file mode: the four ssm-written files validate" "[ $rc -eq 0 ]"

# =============================================================================
echo "== unknown source =="
set +e
SECRET_SOURCE=bogus ENV_FILE="$WORK/x" "$SHIM" >/dev/null 2>&1
rc=$?
set -e
check "unknown SECRET_SOURCE aborts non-zero" "[ $rc -ne 0 ]"

echo
echo "fetch-secrets.test: $PASS passed, $FAIL failed"
[ "$FAIL" -eq 0 ]
