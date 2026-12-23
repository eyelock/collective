#!/usr/bin/env bash
# web-health sensor — curls every Collective service's /health endpoint
# and reports a JSON summary. Used by loop drivers to confirm the stack
# is up before invoking a focus.
#
# Exit 0 = every service answered 200. Exit 1 = at least one did not.
# Declared `advisory` in .agents/harness/plugin.json: a stack that is not
# running is a plumbing fact, not a defect in the code under test, so it
# reports loudly without gating the run.
#
# The probe list is the local stack by default. A `web-health-targets` file in
# the WORKING DIRECTORY overrides it, one `name:port` per line — which is what
# makes this sensor calibratable: it probes fixed localhost ports, so without
# an override a reference fixture could not change what it observes, and
# `--calibrate` would be measuring whether the developer's stack happened to
# be running.
set -uo pipefail

TARGETS_FILE="${WEB_HEALTH_TARGETS:-$PWD/web-health-targets}"

services=()
if [ -f "$TARGETS_FILE" ]; then
  while IFS= read -r line; do
    case "$line" in ''|'#'*) continue;; esac
    services+=("$line")
  done < "$TARGETS_FILE"
fi
if [ "${#services[@]}" -eq 0 ]; then
  services=(
    "gateway:7100"
    "registry:7101"
    "concierge:7200"
    "meter:7300"
    "notifier:7400"
    "web:7500"
  )
fi

healthy=0
total=0
results=()

for entry in "${services[@]}"; do
  name=${entry%%:*}
  port=${entry##*:}
  total=$((total + 1))
  # curl writes the code to stdout AND exits non-zero when it cannot connect,
  # so `|| echo 000` used to CONCATENATE a second sentinel — producing
  # "000000", which is not valid JSON once interpolated below. Take curl's
  # own output and only substitute on a failed assignment.
  status=$(curl -s -o /dev/null -w "%{http_code}" --max-time 2 "http://localhost:${port}/health" 2>/dev/null) || status="000"
  [ -n "$status" ] || status="000"
  # 10# forces base-10 so "000" is 0 rather than an octal literal, and drops
  # the leading zeros JSON forbids.
  code=$((10#$status))
  if [ "$status" = "200" ]; then
    healthy=$((healthy + 1))
    results+=("{\"name\":\"$name\",\"port\":$port,\"status\":\"ok\",\"http\":$code}")
  else
    results+=("{\"name\":\"$name\",\"port\":$port,\"status\":\"down\",\"http\":$code}")
  fi
done

# Join results with commas.
joined=$(IFS=,; echo "${results[*]}")

cat <<JSON
{
  "schema": "collective.sensors.web-health.v1",
  "healthy_count": $healthy,
  "total_count":   $total,
  "all_healthy":   $([ "$healthy" = "$total" ] && echo "true" || echo "false"),
  "services":      [$joined]
}
JSON

# The verdict a gate reads. Anything short of every probe answering 200 is a
# finding; the script must not fall off the end reporting success.
[ "$healthy" = "$total" ] || exit 1
exit 0
