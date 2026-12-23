#!/usr/bin/env bash
# ensure-data-volumes.sh — create the durable, EXTERNAL data volumes (#292, ADR-0130).
#
# The durable volumes (postgres-data, caddy-data, caddy-config) are declared
# `external: true` in compose.yml so compose can NEVER recreate or delete them and
# the "Volume … exists but doesn't match configuration … Recreate (data will be
# lost)?" prompt cannot fire on any invocation. `external` means compose won't
# CREATE them either — so this script does, idempotently, before the rollout.
#
# deploy.sh and restore.sh call this before the first compose command that mounts
# a durable volume. It is also safe to run standalone on a fresh box.
#
#   ensure-data-volumes.sh
#
# Mode:
#   - On a DATA-VOLUME box (COLLECTIVE_COMPOSE_OVERLAY contains
#     compose.data-volume.yml or compose.infra.data-volume.yml — set by
#     cloud-init when an EBS data volume is attached, ADR-0112), each volume is
#     bind-mounted to $COLLECTIVE_DATA_MOUNT/<sub> so the data SURVIVES box
#     replacement. cloud-init mounts the volume and creates the subdirs before
#     the first deploy.
#   - Anywhere else, they are plain Docker-managed local volumes.
#
# Topology (ADR-0163, #519): the durable set rides whichever project owns the
# datastore. Legacy single-stack = collective-prod (compose.yml). Split box =
# collective-infra (compose.infra.yml owns postgres + caddy; channel projects
# hold no durable state at all) — the infra bring-up passes
# COLLECTIVE_PROJECT=collective-infra.
#
# Idempotent: a volume that already exists is left exactly as-is (so an existing
# box, where compose originally created these as bind mounts, is a pure no-op —
# its data is untouched). `docker volume create` is itself idempotent by name.
set -euo pipefail

DATA_MOUNT="${COLLECTIVE_DATA_MOUNT:-/mnt/collective-data}"
COMPOSE_OVERLAY="${COLLECTIVE_COMPOSE_OVERLAY:-}"
# The compose project (compose.yml `name:`). External volume names are pinned to
# "<project>_<vol>" to match what exists on the box — keep this in sync with the
# `name:` fields in compose.yml.
PROJECT="${COLLECTIVE_PROJECT:-collective-prod}"

log() { printf '  %s\n' "$*"; }
die() { printf '\nensure-data-volumes: %s\n' "$*" >&2; exit 1; }

# Is <path> the target of a real mounted filesystem (not just a directory)?
# Reads the kernel mount table directly so this depends on nothing but the shell
# and /proc — no `mountpoint`/`findmnt` binary. Column 2 of /proc/mounts is the
# mount target; we exact-match the path. (cloud-init creates $DATA_MOUNT as a
# plain dir then mounts the EBS disk onto it, so there is no symlink to resolve.)
is_mounted() {
  local target="$1"
  [ -r /proc/mounts ] || die "/proc/mounts unreadable — cannot verify $target is mounted"
  awk -v t="$target" '$2 == t { found = 1 } END { exit found ? 0 : 1 }' /proc/mounts
}

# Bind to the EBS data volume only on a data-volume box (either overlay name —
# single-stack or the split's infra layer).
BIND=false
case " $COMPOSE_OVERLAY " in
  *compose.data-volume.yml* | *compose.infra.data-volume.yml*) BIND=true ;;
esac

command -v docker >/dev/null || die "docker not on PATH"

# The durable, external volumes: <subdir-under-data-mount> == <bare volume key>.
DURABLE="postgres-data caddy-data caddy-config"

for sub in $DURABLE; do
  name="${PROJECT}_${sub}"
  if docker volume inspect "$name" >/dev/null 2>&1; then
    log "volume $name present — left as-is"
    continue
  fi
  if $BIND; then
    # A data-volume box MUST have the EBS volume mounted (cloud-init does this).
    # Refuse to silently create a root-disk volume that a box replace would wipe.
    is_mounted "$DATA_MOUNT" \
      || die "data-volume box but $DATA_MOUNT is not a mounted filesystem — refusing to create $name on the root disk (it would be lost on box replacement). Check cloud-init / fstab."
    mkdir -p "$DATA_MOUNT/$sub"
    docker volume create --driver local \
      --opt type=none --opt o=bind --opt device="$DATA_MOUNT/$sub" "$name" >/dev/null
    log "created $name (bind $DATA_MOUNT/$sub)"
  else
    docker volume create "$name" >/dev/null
    log "created $name (local)"
  fi
done
