#!/usr/bin/env bash
# Offline tests for deploy-infra.sh (#519). No Docker/box: a mock `docker` on
# PATH records compose argv and answers the health polls, and stub ensure-*
# scripts record they ran — proving the wiring (project pin, overlay
# resolution, env-file plumbing, fail-closed guards) without infra. Run:
# ./deploy-infra.test.sh
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
DI="$HERE/deploy-infra.sh"
PASS=0; FAIL=0
ok()    { printf '  ok   %s\n' "$*"; PASS=$((PASS + 1)); }
bad()   { printf '  FAIL %s\n' "$*" >&2; FAIL=$((FAIL + 1)); }
check() { if eval "$2"; then ok "$1"; else bad "$1 — assertion failed: $2"; fi; }

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
export MOCK_CALLS="$WORK/calls"

# Fake PROD_DIR with the compose files + recording ensure-* stubs.
PDIR="$WORK/opt"; mkdir -p "$PDIR"
cp "$HERE/compose.infra.yml" "$HERE/compose.infra.box.yml" "$HERE/compose.infra.data-volume.yml" "$HERE/compose.infra.channel-networks.yml" "$PDIR/"
for s in ensure-shared-network.sh ensure-data-volumes.sh; do
  printf '#!/usr/bin/env bash\necho "STUB %s: COLLECTIVE_PROJECT=${COLLECTIVE_PROJECT:-} OVERLAY=${COLLECTIVE_COMPOSE_OVERLAY:-}" >> "$MOCK_CALLS"\n' "$s" > "$PDIR/$s"
  chmod +x "$PDIR/$s"
done

# mock docker: records compose argv; `compose ... ps` reports healthy/running.
MOCKBIN="$WORK/bin"; mkdir -p "$MOCKBIN"
cat > "$MOCKBIN/docker" <<'MOCK'
#!/usr/bin/env bash
set -euo pipefail
echo "DOCKER: $*" >> "$MOCK_CALLS"
for a in "$@"; do
  if [ "$a" = "ps" ]; then
    printf 'postgres healthy\nkeycloak healthy\nsecurity-scanner healthy\npgbackrest healthy\n'   # health format
    printf 'caddy running\n'                                            # state format (same call shape)
    exit 0
  fi
done
exit 0
MOCK
chmod +x "$MOCKBIN/docker"
# mock aws: no token available — keeps the offline run off the network and the
# GHCR-login branch silent (the dev machine may have real aws creds on PATH).
printf '#!/usr/bin/env bash\nexit 255\n' > "$MOCKBIN/aws"
chmod +x "$MOCKBIN/aws"

ENVF="$WORK/infra.env"
cat > "$ENVF" <<EOF
POSTGRES_PASSWORD=x
COLLECTIVE_IMAGE_TAG=v1.2.3
COLLECTIVE_INFRA_COMPOSE_OVERLAY=$PDIR/compose.infra.box.yml $PDIR/compose.infra.data-volume.yml
EOF

run_di() {
  : > "$MOCK_CALLS"
  set +e
  OUT="$(PATH="$MOCKBIN:$PATH" COLLECTIVE_PROD_DIR="$PDIR" COLLECTIVE_INFRA_ENV_FILE="$1" \
    COLLECTIVE_HEALTH_TIMEOUT=10 "${@:2}" "$DI" 2>&1)"
  RC=$?
  set -e
}

# =============================================================================
echo "== converge with env-file overlays =="
run_di "$ENVF"
check "exits 0"                          "[ $RC -eq 0 ]"
check "shared network ensured"           "grep -q 'STUB ensure-shared-network.sh' '$MOCK_CALLS'"
check "volumes ensured for infra project" "grep -q 'ensure-data-volumes.sh: COLLECTIVE_PROJECT=collective-infra' '$MOCK_CALLS'"
check "volumes see the data-volume overlay" "grep 'ensure-data-volumes' '$MOCK_CALLS' | grep -q 'compose.infra.data-volume.yml'"
check "compose pinned to collective-infra" "grep '^DOCKER: compose' '$MOCK_CALLS' | grep -q -- '-p collective-infra'"
check "base + both overlays layered"     "grep '^DOCKER: compose.*up -d' '$MOCK_CALLS' | grep -q 'compose.infra.yml' && grep '^DOCKER: compose.*up -d' '$MOCK_CALLS' | grep -q 'compose.infra.box.yml' && grep '^DOCKER: compose.*up -d' '$MOCK_CALLS' | grep -q 'compose.infra.data-volume.yml'"
check "env-file passed to compose"       "grep '^DOCKER: compose.*up -d' '$MOCK_CALLS' | grep -q -- \"--env-file $ENVF\""
check "reports converged"                "grep -q 'infra layer converged' <<<\"\$OUT\""
check "health gate covers the scanner"   "grep -q 'security-scanner healthy' <<<\"\$OUT\""

check "no channel networks unless asked for" "! grep -q 'compose.infra.channel-networks.yml' '$MOCK_CALLS'"

echo "== channel networks =="
{ cat "$ENVF"; echo CHANNEL_NETWORKS=split; } > "$WORK/split.env"
run_di "$WORK/split.env"
check "exits 0"                          "[ $RC -eq 0 ]"
check "layers the channel networks overlay" "grep '^DOCKER: compose.*up -d' '$MOCK_CALLS' | grep -q 'compose.infra.channel-networks.yml'"

echo "== fail-closed guards =="
run_di "$WORK/nonexistent.env"
check "missing env-file aborts"          "[ $RC -ne 0 ] && grep -q 'infra env-file missing' <<<\"\$OUT\""
printf 'POSTGRES_PASSWORD=x\n' > "$WORK/notag.env"
run_di "$WORK/notag.env"
check "missing image tag aborts"         "[ $RC -ne 0 ] && grep -q 'COLLECTIVE_IMAGE_TAG not set' <<<\"\$OUT\""
printf 'POSTGRES_PASSWORD=x\nCOLLECTIVE_IMAGE_TAG=v1\nCOLLECTIVE_INFRA_COMPOSE_OVERLAY=/nope.yml\n' > "$WORK/badoverlay.env"
run_di "$WORK/badoverlay.env"
check "missing overlay file aborts"      "[ $RC -ne 0 ] && grep -q 'infra overlay not found' <<<\"\$OUT\""

echo "== default overlay when none configured =="
printf 'POSTGRES_PASSWORD=x\nCOLLECTIVE_IMAGE_TAG=v1\n' > "$WORK/plain.env"
run_di "$WORK/plain.env"
check "exits 0"                          "[ $RC -eq 0 ]"
check "defaults to the box overlay"      "grep '^DOCKER: compose.*up -d' '$MOCK_CALLS' | grep -q 'compose.infra.box.yml'"
check "no data-volume overlay by default" "! grep '^DOCKER: compose.*up -d' '$MOCK_CALLS' | grep -q 'data-volume'"

# =============================================================================
echo "== ingress TLS posture wiring (#519 catch #10) =="
check "Caddyfile imports the tls-mode snippet by env" \
  "grep -q 'import tls-mode-{\$COLLECTIVE_INGRESS_TLS:live}.conf' '$HERE/caddy/Caddyfile'"
check "live posture snippet exists"    "[ -f '$HERE/caddy/tls-mode-live.conf' ]"
check "pending posture snippet issues internal certs" \
  "grep -qx 'local_certs' '$HERE/caddy/tls-mode-pending.conf'"
check "compose passes the posture env to caddy" \
  "grep -q 'COLLECTIVE_INGRESS_TLS: \${COLLECTIVE_INGRESS_TLS:-live}' '$HERE/compose.infra.yml'"
check "verify accepts internal issuer only in pending posture" \
  "grep -q 'INGRESS_TLS.*pending.*TLS_POSTURE_FLAGS=(-k)' '$HERE/provision-verify.sh' || { grep -q 'TLS_POSTURE_FLAGS=(-k)' '$HERE/provision-verify.sh' && grep -q 'INGRESS_TLS=\"\${COLLECTIVE_INGRESS_TLS:-live}\"' '$HERE/provision-verify.sh'; }"
check "deploy passes posture to the verify gate" \
  "grep -q 'COLLECTIVE_INGRESS_TLS=\"\${COLLECTIVE_INGRESS_TLS:-live}\"' '$HERE/deploy.sh'"

# =============================================================================
echo "== an unreachable backup repository (no Postgres restart, sidecar recovers) =="
svc() {  # svc FILE NAME -> that service's block
  awk -v s="  $2:" '$0==s{on=1;next} on && /^  [a-z]/{on=0} on && /^[a-z]/{on=0} on' "$HERE/$1"
}
for f in compose.infra.yml compose.yml; do
  check "$f: postgres is not PID 1" "svc $f postgres | grep -qx '    init: true'"
done
check "the box sidecar restarts after a failed start-up check" \
  "svc compose.infra.box.yml pgbackrest | grep -qx '    restart: unless-stopped'"
check "the healthcheck names the database the server creates" \
  "svc compose.infra.yml postgres | grep -q 'pg_isready -U collective -d keycloak'"

# =============================================================================
printf '\ndeploy-infra.test: %d passed, %d failed\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ]
