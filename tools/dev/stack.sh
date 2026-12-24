#!/usr/bin/env bash
# Headless dev stack — bring the backend (and web) up/down WITHOUT the interactive
# `make dev` mprocs TUI. For running the stack in a non-interactive context (e.g.
# an agent driving the app, CI-like local runs, or leaving it up while away).
#
#   tools/dev/stack.sh up      infra (postgres+keycloak+greenmail) + migrate + Go services + concierge + collective-mcp + web
#   tools/dev/stack.sh down    stop the Go services + `docker compose down`
#   tools/dev/stack.sh web     rebuild + restart ONLY web (fast UI iteration)
#   tools/dev/stack.sh status  port-health summary
#
# Mirrors mprocs.yaml (service env) and ci.yml's headless launch (build + run as
# background processes), minus air/hot-reload. Use `tools/dev/stack.sh web` to
# pick up template/static/Go changes in web.
#
# Why 127.0.0.1 everywhere (not localhost): on macOS `localhost` resolves to ::1
# first and the Go services bind IPv4-only, so an inter-service `localhost` dial
# is refused (the registry's gateway-JWKS prime then fatals). Forcing 127.0.0.1 —
# including GATEWAY_PUBLIC_URL so the gateway's minted `iss` matches the
# registry's COLLECTIVE_ISSUER skew guard (#218) — keeps every hop on IPv4.
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
RUN="${TMPDIR:-/tmp}/collective-detached"
mkdir -p "$RUN/logs"
KEY=0000000000000000000000000000000000000000000000000000000000000000
GW=http://127.0.0.1:7100
REG=http://127.0.0.1:7101
MET=http://127.0.0.1:7300
CON=http://127.0.0.1:7200
MCP=http://127.0.0.1:7201

say() { echo "── $*"; }

wait_http() { # url, label, max-tries
  for _ in $(seq 1 "${3:-40}"); do
    curl -sf -o /dev/null --max-time 2 "$1" 2>/dev/null && return 0
    sleep 1
  done
  echo "!! timed out waiting for $2 ($1)"; return 1
}

# kill_stale_watchers is a hard backstop for concierge/collective-mcp: `tsx
# watch` forks an internal child worker distinct from the PID captured via $!
# right after backgrounding it, so `kill "$(cat concierge.pid)"` only reaches
# the wrapper — the actual long-lived watcher survives as an orphan whenever
# the wrapper dies without cleanly signaling its child (terminal force-quit, a
# killed `make dev` bypassing its EXIT trap, a crashed prior stack.sh session).
# Pattern-matched, not pidfile-based, so it catches orphans from ANY prior
# session, not just this one's. Run before both `up` (so a stale watcher never
# fights a fresh one for :7200/:7201) and `down` (so nothing survives behind).
kill_stale_watchers() {
  pkill -f "tsx.*watch.*src/index\.ts" 2>/dev/null || true
}

cmd_web() {
  say "build + (re)launch web"
  (cd "$ROOT/services/web" && go build -o "$RUN/web" ./) || { echo "build web failed"; exit 1; }
  pkill -f "$RUN/web" 2>/dev/null || true
  sleep 0.4
  ( cd "$ROOT/services/web" && WEB_PORT=7500 DOCS_DIR=../../docs \
      GATEWAY_URL=$GW REGISTRY_URL=$REG METER_URL=$MET CONCIERGE_URL=$CON \
      nohup "$RUN/web" > "$RUN/logs/web.log" 2>&1 & )
  for _ in $(seq 1 25); do
    [ "$(curl -s -o /dev/null -w '%{http_code}' --max-time 2 http://localhost:7500/ 2>/dev/null)" = "302" ] \
      && { say "web up (:7500)"; return 0; }
    sleep 0.4
  done
  echo "!! web did not come up; tail:"; tail -5 "$RUN/logs/web.log"; return 1
}

cmd_up() {
  cd "$ROOT"
  say "clearing any stale concierge/collective-mcp watchers from a prior session"
  kill_stale_watchers
  # The same make targets 'make dev' runs: node deps, the @collective/mcp-tools
  # build that collective-mcp imports, and the dev signing key. All three are
  # gitignored, so a fresh checkout has none of them.
  say "node deps, MCP tools and dev signing key"
  make --no-print-directory collective-mcp-deps dev-keys || { echo "SETUP FAILED"; exit 1; }
  say "infra: postgres + greenmail + security-scanner"
  # security-scanner (ADR-0145, S6) — the gateway's SECURITY_SCANNER_URL points
  # at it, but nothing previously started the container in the detached dev
  # flow, so security scans always 404'd here even though the endpoint code
  # was fine.
  docker compose up -d --remove-orphans postgres greenmail security-scanner >/dev/null 2>&1
  say "waiting for postgres…"
  until docker compose exec -T postgres pg_isready -U collective >/dev/null 2>&1; do sleep 1; done
  say "migrations (go run ./tools/migrate up)"
  (cd tools/migrate && go run . up) || { echo "MIGRATE FAILED"; exit 1; }
  ./tools/dev/seed-platform-admin.sh || { echo "PLATFORM ADMIN SEED FAILED"; exit 1; }
  say "infra: keycloak (needs its schema from migrate first — ADR-0123)"
  docker compose up -d --remove-orphans keycloak >/dev/null 2>&1
  say "waiting for keycloak realm c0 (up to 60s)…"
  wait_http http://localhost:8080/realms/c0/.well-known/openid-configuration keycloak 40 || exit 1

  local PEM; PEM="$(cat "$ROOT/infra/dev/collective-signing.pem")"
  say "building Go services"
  for s in gateway registry meter notifier logger; do
    (cd "$ROOT/services/$s" && go build -o "$RUN/$s" ./) || { echo "BUILD $s FAILED"; exit 1; }
  done
  for s in gateway registry meter notifier logger; do pkill -f "$RUN/$s" 2>/dev/null || true; done
  sleep 0.5

  say "launch gateway"
  # OUTBOUND_ALLOWED_HOSTS lets the gateway and registry reach the loopback
  # calendar and git fixtures of e2e chapters 66, 68 and 70.
  # GOLD_SWEEP_TOKEN enables POST /v1/internal/gold-sweep (ADR-0146) — a
  # dev/e2e-only value so e2e chapter 64 can force a Gold sweep tick instead
  # of waiting for the real hourly PeriodicJob; unset in production.
  # SHADOW_SCAN_DISPATCH_TOKEN is the same pattern for POST
  # /v1/internal/shadow-scan-dispatch (ADR-0181 §Slice 3), e2e chapter 70.
  # ROUTING_CANDIDATE_SWEEP_TOKEN is the same pattern for the ADR-0159 §3-§5
  # hot-skill detection tick, forced by e2e chapter 68.
  ( cd "$ROOT/services/gateway" && COLLECTIVE_ROOT_KEY=$KEY COLLECTIVE_SIGNING_KEY_PEM="$PEM" \
      COLLECTIVE_PROVISIONER_SECRET=dev-provisioner-secret REGISTRY_URL=$REG GATEWAY_PUBLIC_URL=$GW \
      GOLD_SWEEP_TOKEN=dev-gold-sweep-token SHADOW_SCAN_DISPATCH_TOKEN=dev-shadow-scan-dispatch-token \
      ROUTING_CANDIDATE_SWEEP_TOKEN=dev-routing-sweep-token \
      SECURITY_SCANNER_URL=http://localhost:7700 OUTBOUND_ALLOWED_HOSTS=127.0.0.1,localhost \
      nohup "$RUN/gateway" > "$RUN/logs/gateway.log" 2>&1 & )
  wait_http "$GW/v1/.well-known/jwks.json" gateway 40 || { tail -5 "$RUN/logs/gateway.log"; exit 1; }
  say "gateway ready (:7100)"

  say "launch registry"
  # DRIFT_MANUAL_CHECK_MIN_INTERVAL_SECONDS=1 tightens the on-demand
  # check-update floor (default 15min, ADR-0181 §Slice 2) so e2e chapter 70
  # can call check-update more than once per run.
  ( cd "$ROOT/services/registry" && COLLECTIVE_ROOT_KEY=$KEY COLLECTIVE_ISSUER=$GW GATEWAY_URL=$GW \
      DRIFT_MANUAL_CHECK_MIN_INTERVAL_SECONDS=1 OUTBOUND_ALLOWED_HOSTS=127.0.0.1,localhost \
      nohup "$RUN/registry" > "$RUN/logs/registry.log" 2>&1 & )
  for _ in $(seq 1 40); do
    [ "$(curl -s -o /dev/null -w '%{http_code}' --max-time 2 $REG/ 2>/dev/null)" != "000" ] && break; sleep 1
  done
  say "registry ready (:7101)"

  say "launch meter / notifier / logger"
  ( cd "$ROOT/services/meter" && GATEWAY_URL=$GW REGISTRY_URL=$REG \
      nohup "$RUN/meter" > "$RUN/logs/meter.log" 2>&1 & )
  # GATEWAY_PUBLIC_URL must match the gateway's (its signer issuer): the
  # notifier mints call-tokens with iss=GATEWAY_PUBLIC_URL and the gateway
  # verifies iss against its own — defaulting one to localhost while the other
  # runs as 127.0.0.1 401s every internal delivery/creds-refresh hop.
  # EXPIRY_TICK_INTERVAL=2s matches CI (ci.yml / e2e-nightly.yml): the
  # SLA-breach sweep defaults to 60s, but e2e chapter 34 uses 4s response
  # windows and polls for ~30s — against the default tick it always times
  # out when the suite runs on this stack.
  ( cd "$ROOT/services/notifier" && OUTBOUND_ALLOWED_HOSTS=127.0.0.1,localhost NOTIFIER_POLL_INTERVAL=200ms EXPIRY_TICK_INTERVAL=2s COLLECTIVE_SIGNING_KEY_PEM="$PEM" \
      INBOUND_DKIM_RECORDS_FILE="$ROOT/infra/dev/dkim-records" \
      GATEWAY_URL=$GW REGISTRY_URL=$REG GATEWAY_PUBLIC_URL=$GW nohup "$RUN/notifier" > "$RUN/logs/notifier.log" 2>&1 & )
  ( cd "$ROOT/services/logger" && DEMAND_RETENTION_SWEEP_SECONDS=5 FORUM_RETENTION_SWEEP_SECONDS=5 \
      nohup "$RUN/logger" > "$RUN/logs/logger.log" 2>&1 & )
  sleep 2

  say "launch concierge"
  # Node/TS, not a Go binary — no $RUN/concierge to pkill -f against, so track
  # its PID explicitly. Runs tsx directly (not `pnpm run dev`) so $! is the
  # actual watched process, not a pnpm wrapper we'd fail to kill on down.
  [ -d "$ROOT/services/concierge/node_modules" ] || { cd "$ROOT" && pnpm install; }
  ( cd "$ROOT/services/concierge" || exit 1
    GATEWAY_URL=$GW REGISTRY_URL=$REG \
      nohup ./node_modules/.bin/tsx watch src/index.ts > "$RUN/logs/concierge.log" 2>&1 &
    echo $! > "$RUN/concierge.pid" )
  wait_http "$CON/health" concierge 40 || { tail -5 "$RUN/logs/concierge.log"; exit 1; }
  say "concierge ready (:7200)"

  say "launch collective-mcp"
  # Node/TS, same PID-tracking rationale as concierge above. Without this the
  # concierge's tool loop can never reach the MCP tool catalogue — every chat
  # turn silently falls back to MCP_UNAVAILABLE_REPLY, which reads like a
  # config problem rather than "this service was never started" (a real gap
  # this script had until now — mprocs.yaml always launched it, stack.sh didn't).
  ( cd "$ROOT/adapters/collective-mcp" || exit 1
    DATABASE_URL='postgres://collective:dev@localhost:5432/collective?sslmode=disable' \
      nohup ./node_modules/.bin/tsx watch src/index.ts > "$RUN/logs/collective-mcp.log" 2>&1 &
    echo $! > "$RUN/collective-mcp.pid" )
  wait_http "$MCP/health" collective-mcp 40 || { tail -5 "$RUN/logs/collective-mcp.log"; exit 1; }
  say "collective-mcp ready (:7201)"

  cmd_web
  cmd_status
}

cmd_down() {
  say "stopping Go services + web + concierge + collective-mcp"
  for s in gateway registry meter notifier logger web; do pkill -f "$RUN/$s" 2>/dev/null || true; done
  for pidfile in concierge.pid collective-mcp.pid; do
    if [ -f "$RUN/$pidfile" ]; then
      kill "$(cat "$RUN/$pidfile")" 2>/dev/null || true
      rm -f "$RUN/$pidfile"
    fi
  done
  kill_stale_watchers
  sleep 0.5
  say "docker compose down"
  (cd "$ROOT" && docker compose down --remove-orphans 2>&1 | tail -3)
  say "stack down"
}

cmd_status() {
  echo ""
  say "stack status:"
  printf "   gateway  :7100 -> %s\n" "$(curl -s -o /dev/null -w '%{http_code}' --max-time 2 $GW/ 2>/dev/null)"
  printf "   registry :7101 -> %s\n" "$(curl -s -o /dev/null -w '%{http_code}' --max-time 2 $REG/ 2>/dev/null)"
  printf "   concierge:7200 -> %s\n" "$(curl -s -o /dev/null -w '%{http_code}' --max-time 2 $CON/health 2>/dev/null)"
  printf "   coll-mcp :7201 -> %s\n" "$(curl -s -o /dev/null -w '%{http_code}' --max-time 2 $MCP/health 2>/dev/null)"
  printf "   meter    :7300 -> %s\n" "$(curl -s -o /dev/null -w '%{http_code}' --max-time 2 $MET/ 2>/dev/null)"
  printf "   notifier :7400 -> %s\n" "$(curl -s -o /dev/null -w '%{http_code}' --max-time 2 http://127.0.0.1:7400/ 2>/dev/null)"
  printf "   keycloak :8080 -> %s\n" "$(curl -s -o /dev/null -w '%{http_code}' --max-time 2 http://localhost:8080/realms/c0/.well-known/openid-configuration 2>/dev/null)"
  printf "   web      :7500 -> %s\n" "$(curl -s -o /dev/null -w '%{http_code}' --max-time 2 http://localhost:7500/ 2>/dev/null)"
}

case "${1:-}" in
  up)     cmd_up ;;
  down)   cmd_down ;;
  web)    cmd_web ;;
  status) cmd_status ;;
  *) echo "usage: tools/dev/stack.sh {up|down|web|status}"; exit 1 ;;
esac
