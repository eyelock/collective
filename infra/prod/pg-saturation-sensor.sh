#!/usr/bin/env bash
# pg-saturation-sensor.sh — the ADR-0163 §5 Postgres saturation tripwire.
#
# ADR-0163 §5 accepts one honest trade-off of the one-box, three-database split:
# the databases isolate SCHEMA and DATA, not COMPUTE. Both channels share ONE
# Postgres server, so an edge-channel bug (a runaway query, a seed loop) can peg
# shared CPU/IO that the PROD channel — c1's real tenants — would feel. The ADR
# makes this survivable with a tripwire, in its own words: "the existing box
# health sensors must alarm on sustained Postgres CPU/IO saturation BEFORE prod
# tenants notice — added in S5, and S5 is not done without it."
#
# This is that sensor. It runs ON THE BOX on a short timer (see the systemd unit
# at the bottom of this header), samples the shared Postgres container's CPU,
# and — only on SUSTAINED saturation, not a single spike — pages the ops SNS
# topic using the exact ADR-0108 page() path deploy.sh already uses. "Sustained"
# (N consecutive breaches) is the whole point: a backup full or a deploy migrate
# briefly loads Postgres and must NOT page; a real runaway holds the CPU high
# across several samples and MUST.
#
#   pg-saturation-sensor.sh                 sample once, update state, page if sustained
#   pg-saturation-sensor.sh --status        print current state as JSON, page nothing
#   pg-saturation-sensor.sh --reset         clear the breach state (e.g. after a fix)
#
# Env knobs (all overridable; defaults suit the box):
#   PG_SAT_CONTAINER    Postgres container (default collective-infra-postgres-1)
#   PG_SAT_THRESHOLD    CPU%% that counts as saturated (default 85)
#   PG_SAT_SUSTAINED    consecutive breaches before paging (default 3 → with a
#                        1-min timer, ~3 minutes of sustained saturation)
#   PG_SAT_STATE_FILE   breach-count state (default /var/lib/collective/pg-saturation.state)
#   PG_SAT_ENV_FILE     env-file carrying ALERT_TOPIC_ARN (default /etc/collective/env)
#   PG_SAT_TEST_CPU     inject a CPU%% sample instead of reading docker stats —
#                        the test seam that lets this be PROVEN to fire without
#                        actually pegging a CPU (see the local proof in the D1 report)
#   AWS_DEFAULT_REGION  SNS region (default us-east-1)
#
# ── Box wiring (needs the real box — a Terraform/cloud-init change, GATED) ──
# Install alongside the auto-updater units (infra/terraform/modules/
# cloud-init.yaml.tftpl), as its sibling — same pattern, shorter cadence:
#
#   /etc/systemd/system/collective-pg-saturation.service   (Type=oneshot,
#     ExecStart=/opt/collective/pg-saturation-sensor.sh, User=root)
#   /etc/systemd/system/collective-pg-saturation.timer     (OnBootSec=3min,
#     OnUnitActiveSec=1min, Persistent=true, WantedBy=timers.target)
#   runcmd: systemctl enable --now collective-pg-saturation.timer
#
# Adding those three to cloud-init.yaml.tftpl is a one-file Terraform change,
# left OUT of this slice because it can only be applied to a real box (Terraform
# apply is gated — see the collective-infra skill's safety protocol). Tracked as
# the one open item: the sensor logic is built + proven here; installing its
# timer is a box-apply step.
set -uo pipefail

CONTAINER="${PG_SAT_CONTAINER:-collective-infra-postgres-1}"
THRESHOLD="${PG_SAT_THRESHOLD:-85}"
SUSTAINED="${PG_SAT_SUSTAINED:-3}"
STATE_FILE="${PG_SAT_STATE_FILE:-/var/lib/collective/pg-saturation.state}"
ENV_FILE="${PG_SAT_ENV_FILE:-/etc/collective/env}"
REGION="${AWS_DEFAULT_REGION:-us-east-1}"

MODE=sample
case "${1:-}" in
  --status) MODE=status ;;
  --reset)  MODE=reset ;;
  -h|--help) sed -n '2,40p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
  "") ;;
  *) printf 'unknown argument: %s (use --status | --reset)\n' "$1" >&2; exit 2 ;;
esac

# best-effort page via the ops SNS topic (ADR-0108) — the SAME path deploy.sh
# uses. Resolves the topic ARN from the env-file, then SSM via the instance
# role. Off-box (no aws / no arn) it just prints the page — never fails.
page() {
  local subject="$1"; shift
  local arn=""
  [ -f "$ENV_FILE" ] && arn=$(grep -m1 '^ALERT_TOPIC_ARN=' "$ENV_FILE" 2>/dev/null | cut -d= -f2- || true)
  if [ -z "$arn" ] && command -v aws >/dev/null 2>&1; then
    arn=$(aws ssm get-parameter --region "$REGION" --name "/collective/prod/ALERT_TOPIC_ARN" \
      --query Parameter.Value --output text 2>/dev/null || true)
  fi
  if [ -n "$arn" ] && [ "$arn" != "None" ] && command -v aws >/dev/null 2>&1; then
    aws sns publish --region "$REGION" --topic-arn "$arn" --subject "$subject" --message "$*" >/dev/null 2>&1 || true
  fi
  printf '  ⚠ PAGE: %s — %s\n' "$subject" "$*" >&2
}

# read_cpu — the Postgres container's current CPU%, as an integer. The test seam
# PG_SAT_TEST_CPU short-circuits the docker read so the tripwire can be proven to
# fire without pegging a real CPU.
read_cpu() {
  if [ -n "${PG_SAT_TEST_CPU:-}" ]; then printf '%s' "${PG_SAT_TEST_CPU%%.*}"; return; fi
  local raw
  raw="$(docker stats --no-stream --format '{{.CPUPerc}}' "$CONTAINER" 2>/dev/null | tr -d '% ' || true)"
  [ -n "$raw" ] || { printf 'ERR'; return; }
  printf '%s' "${raw%%.*}"   # integer part is plenty for a saturation threshold
}

read_state() { [ -f "$STATE_FILE" ] && cat "$STATE_FILE" 2>/dev/null || printf '0 0'; }  # "<breaches> <paged>"
write_state() { mkdir -p "$(dirname "$STATE_FILE")" 2>/dev/null || true; printf '%s %s' "$1" "$2" >"$STATE_FILE"; }

read -r breaches paged <<<"$(read_state)"
breaches="${breaches:-0}"; paged="${paged:-0}"

if [ "$MODE" = reset ]; then
  write_state 0 0
  echo '{"tripwire":"pg-saturation","action":"reset","breaches":0}'
  exit 0
fi

CPU="$(read_cpu)"

if [ "$MODE" = status ]; then
  printf '{"tripwire":"pg-saturation","container":"%s","cpu_pct":"%s","threshold":%s,"breaches":%s,"sustained":%s,"paged":%s}\n' \
    "$CONTAINER" "$CPU" "$THRESHOLD" "$breaches" "$SUSTAINED" "$paged"
  exit 0
fi

# --- sample mode: update the sustained-breach counter, page on the edge ------
if [ "$CPU" = ERR ]; then
  # Can't read the container — report but don't page (absence != saturation).
  printf '{"tripwire":"pg-saturation","container":"%s","cpu_pct":"unreadable","breaches":%s}\n' "$CONTAINER" "$breaches"
  exit 0
fi

alarm=0
if [ "$CPU" -ge "$THRESHOLD" ]; then
  breaches=$((breaches + 1))
  if [ "$breaches" -ge "$SUSTAINED" ]; then
    alarm=1
    # Page once per sustained episode (edge-triggered): page when we CROSS the
    # threshold-count, not every sample after, so a long saturation doesn't spam.
    if [ "$paged" != 1 ]; then
      page "Collective: Postgres saturation (shared infra)" \
        "Shared Postgres ($CONTAINER) CPU held >= ${THRESHOLD}% for ${breaches} consecutive samples (now ${CPU}%). ADR-0163 §5: one server, per-DB isolation only — an edge-channel load can starve the PROD channel (c1 tenants). Investigate 'docker stats $CONTAINER' + pg_stat_activity on collective_edge/collective_prod BEFORE tenants notice."
      paged=1
    fi
  fi
else
  # Recovered (or never breached) — reset the streak and the paged latch.
  breaches=0; paged=0
fi
write_state "$breaches" "$paged"

printf '{"tripwire":"pg-saturation","container":"%s","cpu_pct":"%s","threshold":%s,"breaches":%s,"sustained":%s,"alarm":%s}\n' \
  "$CONTAINER" "$CPU" "$THRESHOLD" "$breaches" "$SUSTAINED" "$alarm"
