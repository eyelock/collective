#!/usr/bin/env bash
# Offline tests for seed.sh's idempotency gate (ADR-0112). No Docker/DB/infra: a
# MOCK `docker` on PATH answers the psql gate (seeded yes/no) and records any
# heavy run, so we prove the seed SKIPS an already-seeded collective — including
# the upgrade transition (file marker present, seeded_at not yet set) — without
# ever launching demo-seed. Run: ./seed.test.sh
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
SEED="$HERE/seed.sh"
PASS=0; FAIL=0
ok()    { printf '  ok   %s\n' "$*"; PASS=$((PASS + 1)); }
bad()   { printf '  FAIL %s\n' "$*" >&2; FAIL=$((FAIL + 1)); }
check() { if eval "$2"; then ok "$1"; else bad "$1 — assertion failed: $2"; fi; }

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
MOCKBIN="$WORK/bin"; mkdir -p "$MOCKBIN"
export MOCK_CALLS="$WORK/calls"; : > "$MOCK_CALLS"

# mock docker: answers the -tAc query (SELECT → $MOCK_SEEDED, UPDATE → recorded);
# any other `docker run` is the heavy demo-seed/inspect/pull and is recorded so a
# skip path can assert it never ran.
cat > "$MOCKBIN/docker" <<'MOCK'
#!/usr/bin/env bash
set -euo pipefail
q=""; prev=""
for a in "$@"; do [ "$prev" = "-tAc" ] && { q="$a"; break; }; prev="$a"; done
case "${1:-}" in
  run)
    case "$q" in
      "SELECT seeded_at"*)   printf '%s\n' "${MOCK_SEEDED:-f}"; exit 0 ;;
      "UPDATE collectives"*) echo "UPDATE: $q" >> "$MOCK_CALLS"; echo "UPDATE 1"; exit 0 ;;
      *) echo "HEAVY_RUN: $*" >> "$MOCK_CALLS"; exit 0 ;;
    esac ;;
  inspect) echo "172.20.0.9"; exit 0 ;;
  pull|*) exit 0 ;;
esac
MOCK
chmod +x "$MOCKBIN/docker"

mk_env() {  # $1=envfile ; include DATABASE_URL unless $2=nodb
  if [ "${2:-}" = nodb ]; then printf 'DEMO_KAI_PASSWORD=x\n' > "$1"
  else printf 'DATABASE_URL=postgres://collective:p@postgres:5432/collective\nDEMO_KAI_PASSWORD=x\n' > "$1"; fi
}
run_seed() {  # runs seed.sh c0 with the mock; captures output to $OUT, rc to $RC
  : > "$MOCK_CALLS"
  set +e
  OUT="$(PATH="$MOCKBIN:$PATH" COLLECTIVE_ENV_FILE="$1" COLLECTIVE_STATE_DIR="$2" \
    COLLECTIVE_NETWORK=testnet MOCK_SEEDED="${3:-}" \
    "$SEED" c0 c0.example.test v0.0.0-test 2>&1)"
  RC=$?
  set -e
}

# =============================================================================
echo "== DB says seeded → skip, no heavy run =="
ENVF="$WORK/env1"; STATE="$WORK/state1"; mkdir -p "$STATE"; mk_env "$ENVF"
run_seed "$ENVF" "$STATE" t
check "exits 0"                "[ $RC -eq 0 ]"
check "logs 'already seeded'"  "printf '%s' \"\$OUT\" | grep -q 'already seeded'"
check "demo-seed did NOT run"  "! grep -q HEAVY_RUN \"$MOCK_CALLS\""
check "fast-path marker refreshed" "[ -f \"$STATE/seeded-c0\" ]"

echo "== upgrade transition: file marker present, seeded_at unset → backfill + skip =="
ENVF="$WORK/env2"; STATE="$WORK/state2"; mkdir -p "$STATE"; mk_env "$ENVF"; : > "$STATE/seeded-c0"
run_seed "$ENVF" "$STATE" f
check "exits 0"                "[ $RC -eq 0 ]"
check "logs 'backfilling'"     "printf '%s' \"\$OUT\" | grep -q backfilling"
check "issued the backfill UPDATE" "grep -q 'UPDATE: UPDATE collectives' \"$MOCK_CALLS\""
check "demo-seed did NOT run"  "! grep -q HEAVY_RUN \"$MOCK_CALLS\""

echo "== not seeded, no marker → would proceed (heavy run reached) =="
ENVF="$WORK/env3"; STATE="$WORK/state3"; mkdir -p "$STATE"; mk_env "$ENVF"
run_seed "$ENVF" "$STATE" f
# Not a skip path: seed.sh proceeds past the gate. We only assert the gate did
# NOT short-circuit (it reached the caddy/seed machinery — HEAVY_RUN or a non-zero
# from the mocked cert wait). Either way it must NOT have logged a skip.
check "did NOT skip (no 'already seeded'/'backfilling')" \
  "! printf '%s' \"\$OUT\" | grep -qE 'already seeded|backfilling'"

echo "== no DATABASE_URL + file marker → fallback skip =="
ENVF="$WORK/env4"; STATE="$WORK/state4"; mkdir -p "$STATE"; mk_env "$ENVF" nodb; : > "$STATE/seeded-c0"
run_seed "$ENVF" "$STATE" ""
check "exits 0"                "[ $RC -eq 0 ]"
check "logs 'no DATABASE_URL'" "printf '%s' \"\$OUT\" | grep -q 'no DATABASE_URL'"
check "demo-seed did NOT run"  "! grep -q HEAVY_RUN \"$MOCK_CALLS\""

# =============================================================================
printf '\n%d passed, %d failed\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ]
