#!/usr/bin/env bash
# down-split-local.sh — tear down the ADR-0163 S2 local split (both channels +
# infra). Pass -v to also drop the databases (postgres-data volume) for a fully
# fresh next run.
#
#   ./down-split-local.sh       # stop + remove containers, keep the databases
#   ./down-split-local.sh -v    # also drop the databases
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
cd "$HERE"

VOL=""
[ "${1:-}" = "-v" ] && VOL="-v"

# COLLECTIVE_SIGNING_KEY_PEM is interpolated by the channel compose files even on
# `down` — a dummy satisfies the ${VAR:?} guard (nothing is started).
export COLLECTIVE_SIGNING_KEY_PEM="${COLLECTIVE_SIGNING_KEY_PEM:-down-noop}"

docker compose -f compose.channel.yml -f compose.channel.acceptance.yml -p collective-edge --env-file env.edge-channel down $VOL || true
docker compose -f compose.channel.yml -f compose.channel.acceptance.yml -p collective-prod --env-file env.prod-channel down $VOL || true
docker compose -f compose.infra.yml   -f compose.infra.acceptance.yml   -p collective-infra --env-file env.infra        down $VOL || true

# The shared network is external (created out-of-band); remove it only on -v.
if [ -n "$VOL" ]; then
  docker network rm collective-shared 2>/dev/null || true
fi
echo "down"
