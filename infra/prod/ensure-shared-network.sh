#!/usr/bin/env bash
# ensure-shared-network.sh — create the EXTERNAL cross-project network (ADR-0163 S2).
#
# Splitting the one `collective-prod` compose project into three (infra layer +
# prod channel + edge channel, Stage 1 spike) means three isolated compose
# default networks. Infra (postgres, keycloak) and each channel's app services
# still need to reach each other, so they all join one shared, externally
# created network — the cross-project equivalent of ensure-data-volumes.sh's
# out-of-band externals (#292, ADR-0130): compose is never allowed to create or
# remove this network implicitly, so no compose invocation can leave it stale
# or in a "recreate?" prompt state.
#
# Idempotent: a network that already exists is left exactly as-is.
#
#   ensure-shared-network.sh
set -euo pipefail

# Keep this name in sync with the `collective-shared` external network name
# referenced in compose.infra.yml and compose.channel.yml.
# The two per-channel networks are used only where an installation gives each
# channel its own (compose.infra.channel-networks.yml); creating them costs
# nothing otherwise.
NETWORKS=("${COLLECTIVE_SHARED_NETWORK:-collective-shared}" collective-prod-net collective-edge-net)

log() { printf '  %s\n' "$*"; }

command -v docker >/dev/null || { printf '\nensure-shared-network: docker not on PATH\n' >&2; exit 1; }

for network in "${NETWORKS[@]}"; do
  if docker network inspect "$network" >/dev/null 2>&1; then
    log "network $network present — left as-is"
  else
    docker network create "$network" >/dev/null
    log "created $network"
  fi
done
