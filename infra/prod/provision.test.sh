#!/usr/bin/env bash
# Offline tests for provision.sh's channel-aware convergence (#520, ADR-0163).
# No Docker/AWS/infra: mock `aws` + `docker` + a mock seed script on PATH record
# every call, so we prove the channel filter (c0→edge, every other slug→prod),
# the shared-network wiring of the converge container, and that legacy
# (no --channel) behaviour is unchanged — without touching SSM or a stack.
# Run: ./provision.test.sh
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
PROVISION="$HERE/provision.sh"
PASS=0; FAIL=0
ok()    { printf '  ok   %s\n' "$*"; PASS=$((PASS + 1)); }
bad()   { printf '  FAIL %s\n' "$*" >&2; FAIL=$((FAIL + 1)); }
check() { if eval "$2"; then ok "$1"; else bad "$1 — assertion failed: $2"; fi; }

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
MOCKBIN="$WORK/bin"; mkdir -p "$MOCKBIN"
export MOCK_CALLS="$WORK/calls"

# mock aws: serves COLLECTIVES_MANIFEST from $MOCK_MANIFEST, owner passwords from
# $WORK/ssm/<key> (put-parameter writes there, recorded).
cat > "$MOCKBIN/aws" <<'MOCK'
#!/usr/bin/env bash
set -euo pipefail
name=""; value=""; prev=""
for a in "$@"; do
  case "$prev" in --name) name="$a" ;; --value) value="$a" ;; esac
  prev="$a"
done
key="${name##*/}"
case "${1:-} ${2:-}" in
  "ssm get-parameter")
    if [ "$key" = COLLECTIVES_MANIFEST ]; then
      [ -n "${MOCK_MANIFEST:-}" ] || exit 255
      printf '%s\n' "$MOCK_MANIFEST"
    else
      [ -f "$MOCK_SSM_DIR/$key" ] || exit 255
      cat "$MOCK_SSM_DIR/$key"
    fi ;;
  "ssm put-parameter")
    echo "PUT: $key" >> "$MOCK_CALLS"
    printf '%s' "$value" > "$MOCK_SSM_DIR/$key" ;;
  *) exit 0 ;;
esac
MOCK

# mock docker: records run/restart argv; dumps the SECOND --env-file (the temp
# manifest env-file provision.sh assembles — it is deleted on exit, so capture
# its contents at run time).
cat > "$MOCKBIN/docker" <<'MOCK'
#!/usr/bin/env bash
set -euo pipefail
case "${1:-}" in
  run)
    echo "RUN: $*" >> "$MOCK_CALLS"
    envfiles=(); prev=""
    for a in "$@"; do [ "$prev" = "--env-file" ] && envfiles+=("$a"); prev="$a"; done
    [ "${#envfiles[@]}" -ge 2 ] && sed 's/^/TMPENV: /' "${envfiles[1]}" >> "$MOCK_CALLS"
    exit 0 ;;
  restart) echo "RESTART: $2" >> "$MOCK_CALLS"; exit 0 ;;
  pull|*) exit 0 ;;
esac
MOCK
chmod +x "$MOCKBIN/aws" "$MOCKBIN/docker"

# mock seed script: records slug|host.
cat > "$WORK/seed.sh" <<'MOCK'
#!/usr/bin/env bash
echo "SEED: $1|$2" >> "$MOCK_CALLS"
MOCK
chmod +x "$WORK/seed.sh"

MANIFEST='{"collectives":[{"slug":"c1","name":"One","hostname":"c1.example.test","owner":{"username":"dana","email":"d@example.test"}},{"slug":"c0","name":"Zero","hostname":"c0.example.test","seed":true}]}'

ENVF="$WORK/env"; printf 'DATABASE_URL=postgres://x@postgres:5432/db\n' > "$ENVF"

run_provision() {  # run_provision [--channel X] ; captures OUT/RC, resets mocks
  : > "$MOCK_CALLS"
  export MOCK_SSM_DIR="$WORK/ssm"; rm -rf "$MOCK_SSM_DIR"; mkdir -p "$MOCK_SSM_DIR"
  set +e
  OUT="$(PATH="$MOCKBIN:$PATH" MOCK_MANIFEST="${MOCK_MANIFEST-$MANIFEST}" \
    COLLECTIVE_ENV_FILE="$ENVF" COLLECTIVE_SEED_SCRIPT="$WORK/seed.sh" \
    "$PROVISION" "$@" v0.0.0-test 2>&1)"
  RC=$?
  set -e
}

# =============================================================================
echo "== edge channel: converges ONLY c0, joins collective-shared =="
run_provision --channel edge
check "exits 0"                          "[ $RC -eq 0 ]"
check "converge ran"                     "grep -q '^RUN: .*converge' '$MOCK_CALLS'"
check "channel network"                  "grep -q -- '--network collective-edge_default' '$MOCK_CALLS'"
check "shared network joined"            "grep -q -- '--network collective-shared' '$MOCK_CALLS'"
check "manifest keeps c0"                "grep '^TMPENV: COLLECTIVES_MANIFEST=' '$MOCK_CALLS' | grep -q '\"c0\"'"
check "manifest drops c1"                "! grep '^TMPENV: COLLECTIVES_MANIFEST=' '$MOCK_CALLS' | grep -q '\"c1\"'"
check "no owner password minted (c0 has no owner)" "! grep -q '^PUT: OWNER_' '$MOCK_CALLS'"
check "web restart targets edge"         "grep -q '^RESTART: collective-edge-web-1' '$MOCK_CALLS'"
check "seed ran for c0"                  "grep -q '^SEED: c0|c0.example.test' '$MOCK_CALLS'"

echo "== prod channel: converges ONLY c1, mints its owner password =="
run_provision --channel prod
check "exits 0"                          "[ $RC -eq 0 ]"
check "channel network"                  "grep -q -- '--network collective-prod_default' '$MOCK_CALLS'"
check "shared network joined"            "grep -q -- '--network collective-shared' '$MOCK_CALLS'"
check "manifest keeps c1"                "grep '^TMPENV: COLLECTIVES_MANIFEST=' '$MOCK_CALLS' | grep -q '\"c1\"'"
check "manifest drops c0"                "! grep '^TMPENV: COLLECTIVES_MANIFEST=' '$MOCK_CALLS' | grep -q '\"c0\"'"
check "owner password minted for c1"     "grep -q '^PUT: OWNER_C1_PASSWORD' '$MOCK_CALLS'"
check "web restart targets prod"         "grep -q '^RESTART: collective-prod-web-1' '$MOCK_CALLS'"
check "seed did NOT run (c1 not seed:true)" "! grep -q '^SEED:' '$MOCK_CALLS'"

echo "== channel with no tenants: clean no-op =="
MOCK_MANIFEST='{"collectives":[{"slug":"c1","name":"One","hostname":"c1.example.test"}]}' run_provision --channel edge
check "exits 0"                          "[ $RC -eq 0 ]"
check "says nothing to provision"        "grep -q 'no tenants on the edge channel' <<<\"\$OUT\""
check "converge did NOT run"             "! grep -q '^RUN:' '$MOCK_CALLS'"

echo "== legacy (no --channel): full manifest, single network, unchanged =="
run_provision
check "exits 0"                          "[ $RC -eq 0 ]"
check "legacy network"                   "grep -q -- '--network collective-prod_default' '$MOCK_CALLS'"
check "no shared network in legacy"      "! grep -q -- '--network collective-shared' '$MOCK_CALLS'"
check "manifest keeps c0 AND c1"         "grep '^TMPENV: COLLECTIVES_MANIFEST=' '$MOCK_CALLS' | grep -q '\"c0\"' && grep '^TMPENV: COLLECTIVES_MANIFEST=' '$MOCK_CALLS' | grep -q '\"c1\"'"
check "owner password minted for c1"     "grep -q '^PUT: OWNER_C1_PASSWORD' '$MOCK_CALLS'"
check "seed ran for c0"                  "grep -q '^SEED: c0|c0.example.test' '$MOCK_CALLS'"

echo "== bad --channel value rejected =="
run_provision --channel staging
check "exits non-zero"                   "[ $RC -ne 0 ]"
check "names the expectation"            "grep -q 'prod|edge' <<<\"\$OUT\""

echo "== no manifest: nothing to do =="
MOCK_MANIFEST='' run_provision --channel edge
check "exits 0"                          "[ $RC -eq 0 ]"
check "logs no-manifest"                 "grep -q 'no COLLECTIVES_MANIFEST' <<<\"\$OUT\""

# =============================================================================
printf '\n%d passed, %d failed\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ]
