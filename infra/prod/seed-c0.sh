#!/usr/bin/env bash
# seed-c0.sh — run the "c0 at day 60" demo-seed against a live Collective installation.
#
# WORKSTATION / break-glass path. The deploy seeds c0 automatically ON THE BOX via
# infra/prod/seed.sh (driven by provision.sh, ADR-0112 P4) — no Go, no port-forward.
# Use THIS script only to (re)seed by hand from a workstation (needs Go + an SSM
# port-forward to the internal registry). For the box path, see seed.sh.
#
# Builds the demo-seed runner locally (requires Go) and drives it against the
# live c0 stack, producing a fully lived-in collective with projects, reviews,
# consultancies, tasks, forums, and network history.
#
# ADR-0163 S4: c0 is rehomed to the EDGE channel (its DB is collective_edge,
# its containers are the collective-edge-* project) — the DOMAIN's public
# hostname is unchanged (Caddy still fronts it at c0.collectives.eyelock.net,
# now routing to edge instead of the old single project), so this script's
# public-URL surface is unaffected. SSM_PREFIX stays /collective/prod for now
# — a channel-scoped SSM namespace for edge secrets is S3/Phase-C work, not
# this slice; update SSM_PREFIX here once that lands.
#
# The runner needs three services:
#   keycloak  — token endpoint (public via Caddy /auth/) — shared infra, not
#               channel-scoped (ADR-0163 §6)
#   gateway   — interaction + engagement endpoints (public via Caddy /v1/) —
#               now the EDGE channel's gateway
#   registry  — partner/agent/project CRUD (internal only: Caddy exposes its
#               /git/ bundle endpoint and nothing else) — the EDGE channel's
#
# Because registry is internal, you must open an SSM port-forward before running:
#
#   # In a separate terminal — keep it open while seed-c0.sh runs:
#   aws ssm start-session --target <INSTANCE_ID> \
#     --document-name AWS-StartPortForwardingSessionToRemoteHost \
#     --parameters '{"host":["localhost"],"portNumber":["7101"],"localPortNumber":["7101"]}'
#
#   # Optional: Postgres DSN for backdating timestamps (otherwise timestamps are 'now'):
#   aws ssm start-session --target <INSTANCE_ID> \
#     --document-name AWS-StartPortForwardingSessionToRemoteHost \
#     --parameters '{"host":["localhost"],"portNumber":["5432"],"localPortNumber":["25432"]}'
#
# Passwords are read from env vars (DEMO_KAI_PASSWORD etc.) if set, otherwise
# fetched from SSM (requires AWS CLI + credentials scoped to the installation).
#
# RESEED=1 wipes the collective's demo-seed NARRATIVE content first (projects,
# reviews, consultancies, tickets, forums, network edges/minted associates,
# bookings, invitations, …) so the run recreates it from scratch instead of
# upserting on top. It does NOT touch the base personas (partners/workspaces/
# agents — kai/noor/sam/priya/marcus/jo are baked into migrations, not created
# by demo-seed) or the `integrations` table (real external-system connections
# are painful to reconfigure — see tools/demo-seed/wipe.go). Requires
# DEMO_SEED_DSN (the Postgres port-forward) since the wipe runs direct SQL, and
# prompts for interactive confirmation before touching the live box.
#
# Usage:
#   DOMAIN=c0.collectives.eyelock.net ./infra/prod/seed-c0.sh
#   DOMAIN=... DEMO_KAI_PASSWORD=... DEMO_NOOR_PASSWORD=... ... ./infra/prod/seed-c0.sh
#   DOMAIN=... SSM_PREFIX=/collective/prod ./infra/prod/seed-c0.sh
#   DOMAIN=... RESEED=1 DEMO_SEED_DSN=postgres://... ./infra/prod/seed-c0.sh
#
# Environment:
#   DOMAIN            Hostname of the c0 collective (default: c0.collectives.eyelock.net)
#   SSM_PREFIX        SSM path prefix for password fetch (default: /collective/prod)
#   DEMO_*_PASSWORD   Per-persona passwords — skip SSM fetch if ALL six are set
#   DEMO_SEED_DSN     Postgres DSN for backdating (optional; skip if not set)
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"

log()  { printf '  %s\n' "$*"; }
step() { printf '\n==> %s\n' "$*"; }
die()  { printf '\nSEED-C0 ABORTED: %s\n' "$*" >&2; exit 1; }

DOMAIN="${DOMAIN:-c0.collectives.eyelock.net}"
SSM_PREFIX="${SSM_PREFIX:-/collective/prod}"
C0_HOST="$DOMAIN"

# --- preflight ----------------------------------------------------------------
command -v go >/dev/null 2>&1 || die "Go is required (go run builds demo-seed locally)."

# --- password source ----------------------------------------------------------
# Use supplied env vars or fall back to SSM fetch.
PERSONAS="KAI NOOR SAM PRIYA MARCUS JO"
all_set=true
for p in $PERSONAS; do
  varname="DEMO_${p}_PASSWORD"
  eval "v=\${${varname}:-}"
  [ -z "$v" ] && { all_set=false; break; }
done

if ! $all_set; then
  command -v aws >/dev/null 2>&1 || die "AWS CLI is required to fetch passwords from SSM (or set DEMO_*_PASSWORD env vars manually)."
  step "Fetching demo passwords from SSM ($SSM_PREFIX)"
  for p in $PERSONAS; do
    varname="DEMO_${p}_PASSWORD"
    param_name="$SSM_PREFIX/$varname"
    val="$(aws ssm get-parameter --name "$param_name" --with-decryption \
           --query Parameter.Value --output text 2>/dev/null)" \
      || die "could not fetch $param_name from SSM — run 'tofu apply' then gen-secrets.sh first (#249), or set $varname manually."
    export "$varname=$val"
    log "fetched $varname"
  done
fi

# --- registry connectivity check ----------------------------------------------
step "Checking registry port 7101 (requires SSM port-forward)"
if ! (echo > /dev/tcp/localhost/7101) 2>/dev/null; then
  cat >&2 <<'EOF'

Registry port 7101 is not reachable. Open an SSM port-forward in a separate terminal:

  aws ssm start-session --target <INSTANCE_ID> \
    --document-name AWS-StartPortForwardingSessionToRemoteHost \
    --parameters '{"host":["localhost"],"portNumber":["7101"],"localPortNumber":["7101"]}'

Then re-run seed-c0.sh.
EOF
  exit 1
fi
log "registry:7101 reachable"

# --- generate live scenario ---------------------------------------------------
step "Generating live scenario (c0 @ $C0_HOST)"

SCENARIO_LIVE="$(mktemp /tmp/c0-scenario-XXXXXX.yaml)"
trap 'rm -f "$SCENARIO_LIVE"' EXIT

cat > "$SCENARIO_LIVE" <<YAML
# Auto-generated by seed-c0.sh — do not edit by hand.
services:
  keycloak: https://${C0_HOST}/auth
  registry:  http://localhost:7101
  gateway:   https://${C0_HOST}

collective_id:   "0c000000-0000-0000-0000-000000000000"
collective_slug: c0

partners:
  - ref: kai
    password: ${DEMO_KAI_PASSWORD}
  - ref: noor
    password: ${DEMO_NOOR_PASSWORD}
  - ref: sam
    password: ${DEMO_SAM_PASSWORD}
  - ref: priya
    password: ${DEMO_PRIYA_PASSWORD}
  - ref: marcus
    password: ${DEMO_MARCUS_PASSWORD}
  - ref: jo
    password: ${DEMO_JO_PASSWORD}
YAML

# Append the rest of the scenario from the canonical file (everything after
# the `partners:` block — mint_associates, contacts, projects, etc.).
awk '/^mint_associates:/,0' "$REPO_ROOT/tools/demo-seed/scenario.yaml" >> "$SCENARIO_LIVE"
log "scenario written to $SCENARIO_LIVE"

# --- optional wipe (RESEED=1) --------------------------------------------------
WIPE_FLAG=""
if [ "${RESEED:-0}" = "1" ]; then
  [ -n "${DEMO_SEED_DSN:-}" ] || die "RESEED=1 requires DEMO_SEED_DSN (a Postgres port-forward) — the wipe runs direct SQL."
  step "RESEED requested — this WIPES $C0_HOST's demo-seed content (not the base personas, not integrations)"
  printf '\nType the domain (%s) to confirm: ' "$C0_HOST"
  read -r CONFIRM
  [ "$CONFIRM" = "$C0_HOST" ] || die "confirmation did not match — aborted, nothing was touched."
  WIPE_FLAG="-wipe"
fi

# --- run demo-seed ------------------------------------------------------------
step "Running demo-seed against $C0_HOST"

DSN_FLAG=""
if [ -n "${DEMO_SEED_DSN:-}" ]; then
  DSN_FLAG="-db $DEMO_SEED_DSN"
  log "backdating enabled (DSN set)"
else
  log "backdating skipped (DEMO_SEED_DSN not set — timestamps will be 'now')"
fi

# shellcheck disable=SC2086
cd "$REPO_ROOT/tools/demo-seed" && GOWORK=off go run . \
  -scenario "$SCENARIO_LIVE" \
  $DSN_FLAG $WIPE_FLAG

# --- report login credentials -------------------------------------------------
step "c0 is seeded — persona login details"
printf '\n'
printf '  Login URL: https://%s\n' "$C0_HOST"
printf '\n'
for p in $PERSONAS; do
  varname="DEMO_${p}_PASSWORD"
  username="$(echo "$p" | tr '[:upper:]' '[:lower:]')"
  eval "pass=\${${varname}}"
  printf '  %-8s  %s\n' "$username" "$pass"
done
printf '\n'
printf '  Store these credentials — they live in SSM at %s/DEMO_*_PASSWORD.\n' "$SSM_PREFIX"
printf '\n'
