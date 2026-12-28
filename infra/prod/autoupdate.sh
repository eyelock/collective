#!/usr/bin/env bash
# Collective box auto-updater.
#
# Run by a systemd timer every 5 minutes. Converges TWO independent app-service
# channels (ADR-0163 S3) against two SSM parameters:
#   /collective/prod/DESIRED_VERSION  — release tags only (vX.Y.Z)
#   /collective/edge/DESIRED_VERSION  — any tag, including pre-release
# Each channel's DESIRED_VERSION is compared to that channel's own VERSION
# marker (/opt/collective/<channel>.VERSION); a drifted channel is deployed via
# `deploy.sh --channel <channel>`. The two channels converge independently —
# a tick where only edge drifts touches nothing on prod, and vice versa.
#
# A pre-release tag (vX.Y.Z-rc.N) is REJECTED on the prod channel before ever
# calling deploy.sh (which re-checks — defense in depth, ADR-0163 guard #1).
# Edge has no such restriction; that's how a release rehearsal reaches c0.
#
# If a channel's version is current but the COLLECTIVES_MANIFEST has changed,
# tenants are converged (provision.sh) without a redeploy — so adding/editing
# a collective needs no SSH and no release. Tenant provisioning IS channel-
# scoped (#520: each channel owns its own database), so the reconcile runs
# provision.sh once per channel with that channel's env-file; provision.sh
# --channel filters the manifest to that channel's own tenants.
#
# To deploy a new release to prod:
#   aws ssm put-parameter --name /collective/prod/DESIRED_VERSION --value v0.5.1 --overwrite
# To rehearse a pre-release on edge:
#   aws ssm put-parameter --name /collective/edge/DESIRED_VERSION --value v0.6.0-rc.1 --overwrite
# The box picks either up within 5 minutes — no SSH required.
#
# To roll back a channel: set its DESIRED_VERSION to a prior tag. deploy.sh's
# --rollback flag is set automatically when the desired version is older than
# the channel's current one.
set -euo pipefail

# Self-update safety: this script overwrites /opt/collective/ — including ITSELF —
# from the release tarball (the cp below). Replacing a running script in place
# corrupts bash's byte-offset read of it: it resumes mid-line in the NEW file and
# executes a fragment as a command → exit 127 (the "ossing: command not found"
# class that left a fresh box dead-on-arrival every boot). Re-exec from a private
# temp copy first, so the on-disk script can be replaced safely.
if [ "${COLLECTIVE_AUTOUPDATE_REEXEC:-}" != "1" ]; then
  COLLECTIVE_AUTOUPDATE_SELF="$(mktemp)"
  cp -- "$0" "$COLLECTIVE_AUTOUPDATE_SELF"
  chmod +x "$COLLECTIVE_AUTOUPDATE_SELF"
  export COLLECTIVE_AUTOUPDATE_REEXEC=1 COLLECTIVE_AUTOUPDATE_SELF
  exec "$COLLECTIVE_AUTOUPDATE_SELF" "$@"
fi

REGION="${AWS_DEFAULT_REGION:-us-east-1}"
# BOX_SSM_PREFIX holds box-wide ops params that are NOT channel-scoped:
# ALERT_TOPIC_ARN, C0_SUSPENDED, COLLECTIVES_MANIFEST, GITHUB_DEPLOY_TOKEN.
# NOTE: C0_SUSPENDED concerns the edge channel in practice post-S4 (c0's Caddy
# routing rehomes there) — the SSM path itself is unchanged by this slice.
BOX_SSM_PREFIX="/collective/prod"
CHANNELS="prod edge"                          # ADR-0163 S3 — the two app-service channels
PROD_DIR="${COLLECTIVE_PROD_DIR:-/opt/collective}"
REPO="eyelock/collective"
LOG="${COLLECTIVE_AUTOUPDATE_LOG:-/var/log/collective/autoupdate.log}"
INFRA_ENV_FILE="${COLLECTIVE_INFRA_ENV_FILE:-/etc/collective/infra.env}"

log() { printf '%s  %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*" | tee -a "$LOG"; }
die() { log "ERROR: $*"; exit 1; }

# ssm PREFIX KEY — read one SSM parameter under PREFIX (channel- or box-scoped).
ssm() {
  local prefix="$1" key="$2"
  aws ssm get-parameter \
    --region "$REGION" \
    --name "$prefix/$key" \
    --with-decryption \
    --query Parameter.Value \
    --output text 2>/dev/null
}

# Release verification (ADR-0188), from the on-box script directory: this script
# runs from a temporary copy. Absent only on a box not yet populated.
if [ -f "$PROD_DIR/release-lib.sh" ]; then
  # shellcheck source=release-lib.sh
  . "$PROD_DIR/release-lib.sh"
fi

# ensure_manifest TAG — a verified manifest is stored for TAG.
ensure_manifest() {
  local tag="$1" token
  [ -f "$(release_manifest_file "$tag")" ] && return 0
  token=$(ssm "$BOX_SSM_PREFIX" GITHUB_DEPLOY_TOKEN || true)
  [ -n "$token" ] || { log "GITHUB_DEPLOY_TOKEN not in SSM"; return 1; }
  release_fetch_manifest "$tag" "$token" >>"$LOG" 2>&1
}

# confirm_branch CHANNEL TAG — the commit in TAG's stored manifest is on a branch
# CHANNEL may run (ADR-0188).
confirm_branch() {
  local channel="$1" tag="$2" token commit
  token=$(ssm "$BOX_SSM_PREFIX" GITHUB_DEPLOY_TOKEN || true)
  [ -n "$token" ] || { log "GITHUB_DEPLOY_TOKEN not in SSM"; return 1; }
  commit=$(jq -r .commit "$(release_manifest_file "$tag")")
  release_on_branch "$channel" "$commit" "$token" 2>>"$LOG"
}

# is_prerelease_tag TAG — mirrors deploy.sh's guard (ADR-0163 S3 guard #1):
# suffix-based, branch-agnostic. Duplicated deliberately — defense in depth,
# not a shared library, so neither script depends on the other being current.
is_prerelease_tag() {
  case "$1" in
    v[0-9]*.[0-9]*.[0-9]*-*) return 0 ;;
    *) return 1 ;;
  esac
}

# --- tenant reconcile on manifest change (no version bump, no SSH) ------------
# The box converges its tenants to COLLECTIVES_MANIFEST on every deploy (deploy.sh
# → provision.sh). But a manifest EDIT changes no version, so without this the only
# way to apply it is a redeploy or an SSH `provision.sh`. Here the 5-minute timer
# also runs provision.sh whenever the manifest's hash differs from the last
# converged one — so editing the SSM manifest IS the trigger. provision.sh is
# idempotent + verify-after, so a spurious run is a safe no-op.
MANIFEST_MARKER="/var/lib/collective/manifest.sha256"

# manifest_hash prints the sha256 of the current SSM manifest, or returns 1 if no
# manifest is set (so callers can distinguish "absent" from "changed").
manifest_hash() {
  local raw
  raw=$(ssm "$BOX_SSM_PREFIX" COLLECTIVES_MANIFEST || true)
  if [ -z "$raw" ] || [ "$raw" = "None" ]; then
    return 1
  fi
  printf '%s' "$raw" | sha256sum | cut -d' ' -f1
}

# write_manifest_marker records the current manifest hash as "last converged".
write_manifest_marker() {
  local h
  if h=$(manifest_hash); then
    mkdir -p "$(dirname "$MANIFEST_MARKER")"
    printf '%s' "$h" > "$MANIFEST_MARKER"
  fi
}

# reconcile_manifest_if_changed runs provision.sh only when the manifest hash has
# changed since the last converge, updating the marker on success. One run PER
# CHANNEL (#520): each channel converges only its own tenants against its own
# env-file/database. The marker updates only when every channel converged, so a
# half-applied manifest retries next tick.
reconcile_manifest_if_changed() {
  local cur prev channel env_file all_ok=true
  if ! cur=$(manifest_hash); then
    return 0  # no manifest set — nothing to reconcile
  fi
  prev=$(cat "$MANIFEST_MARKER" 2>/dev/null || echo "")
  if [ "$cur" = "$prev" ]; then
    return 0  # unchanged since the last converge
  fi
  if [ ! -x "$PROD_DIR/provision.sh" ]; then
    log "COLLECTIVES_MANIFEST changed but provision.sh not present yet — needs a deploy first"
    return 0
  fi
  log "COLLECTIVES_MANIFEST changed — converging tenants per channel (no version change)"
  for channel in $CHANNELS; do
    env_file="/etc/collective/$channel.env"
    if [ ! -f "$env_file" ]; then
      log "ERROR: [$channel] no env-file at $env_file — cannot converge this channel's tenants"
      all_ok=false
      continue
    fi
    if ! COLLECTIVE_ENV_FILE="$env_file" "$PROD_DIR/provision.sh" --channel "$channel"; then
      log "ERROR: [$channel] provision.sh failed — will retry next tick"
      all_ok=false
    fi
  done
  if [ "$all_ok" = true ]; then
    write_manifest_marker
    log "tenants converged on both channels; manifest marker updated"
  else
    log "ERROR: manifest marker NOT updated (a channel failed above) — will retry next tick"
  fi
}

# --- disk watch (ADR-0108) ---------------------------------------------------
# Runs every tick, BEFORE the version short-circuit below, so a filling disk is
# caught long before it can crash Postgres. Watches the root disk and, on a box
# that has one mounted, the data volume (where Postgres then lives). Pages the
# ops SNS topic on crossing the threshold; a /run state file per disk debounces
# so you are not paged every 5 minutes, and clears when it recovers (re-arm).
# The state file is written only once the page is sent, so a topic that cannot be
# read or a publish that fails is tried again on the next tick.
DISK_THRESHOLD=80
DISK_STATE_DIR="${COLLECTIVE_DISKWATCH_STATE_DIR:-/run}"
DATA_MOUNT="${COLLECTIVE_DATA_MOUNT:-/mnt/collective-data}"

# watch_disk PATH STATE_FILE NAME SUBJECT_PREFIX HINT
watch_disk() {
  local path="$1" state="$2" name="$3" subject="$4" hint="$5" pct msg topic
  pct=$(df --output=pcent "$path" 2>/dev/null | tail -1 | tr -dc '0-9' || true)
  if [ "${pct:-0}" -lt "$DISK_THRESHOLD" ]; then
    rm -f "$state" 2>/dev/null || true
    return 0
  fi
  [ -f "$state" ] && return 0
  msg="Collective box $name at ${pct}% (threshold ${DISK_THRESHOLD}%). $hint See runbooks/incident/disk-full.md."
  log "DISK ALERT: $msg"
  topic=$(ssm "$BOX_SSM_PREFIX" ALERT_TOPIC_ARN || true)
  if [ -n "$topic" ] && aws sns publish --region "$REGION" --topic-arn "$topic" \
    --subject "$subject ${pct}%" --message "$msg" >/dev/null 2>&1; then
    touch "$state"
  else
    log "DISK ALERT not sent for $name — will try again next tick"
  fi
}

watch_disk / "$DISK_STATE_DIR/collective-diskwatch.alerted" "root disk" "Collective: disk" \
  "Investigate before Postgres crashes — most likely WAL if pgBackRest archiving is off."
# mountpoint, not -d: an unmounted directory would report the root disk again.
if mountpoint -q "$DATA_MOUNT" 2>/dev/null; then
  watch_disk "$DATA_MOUNT" "$DISK_STATE_DIR/collective-diskwatch-data.alerted" \
    "data volume ($DATA_MOUNT)" "Collective: data volume" \
    "Postgres lives here: investigate before it crashes — most likely WAL that cannot be archived."
fi

# --- split-box bootstrap + infra self-heal (ADR-0163, #519) -------------------
# A three-layer box carries /etc/collective/bootstrap.conf (written by
# cloud-init: non-secret inputs — SECRET_SOURCE=ssm, ENV_LAYOUT=split,
# INSTALLATION_DOMAIN, CADDY_ACME_EMAIL, the infra overlay list). Sourcing it
# exported means every downstream fetch-secrets call (including deploy.sh's,
# per channel deploy) regenerates the four-file split layout instead of the
# legacy single file. Then the infra layer (postgres/keycloak/caddy/pgbackrest)
# is converged EVERY tick — an already-up layer is a compose no-op; a fresh box
# gets its infra here before the first channel deploy below. A legacy box has
# no bootstrap.conf and skips all of this.
BOOTSTRAP_CONF=/etc/collective/bootstrap.conf
if [ -f "$BOOTSTRAP_CONF" ]; then
  set -a
  # shellcheck disable=SC1090
  . "$BOOTSTRAP_CONF"
  set +a
  if [ ! -f /etc/collective/infra.env ] && [ -x "$PROD_DIR/fetch-secrets.sh" ]; then
    log "split box: env layout missing — running fetch-secrets ($SECRET_SOURCE/$ENV_LAYOUT)"
    "$PROD_DIR/fetch-secrets.sh" >>"$LOG" 2>&1 || die "fetch-secrets (split) failed — cannot bootstrap the env layout"
  fi
  if [ -x "$PROD_DIR/deploy-infra.sh" ]; then
    infra_tag=$(grep -m1 '^COLLECTIVE_IMAGE_TAG=' "$INFRA_ENV_FILE" 2>/dev/null | cut -d= -f2- || true)
    if declare -F is_release_version >/dev/null && is_release_version "$infra_tag" \
      && release_needs_manifest "$infra_tag"; then
      ensure_manifest "$infra_tag" || die "no verified release manifest for infra tag $infra_tag (see $LOG)"
      # This runs every tick, so a confirmed tag is remembered.
      on_main="$(release_manifest_file "$infra_tag").on-main"
      if [ ! -f "$on_main" ]; then
        confirm_branch prod "$infra_tag" || die "infra tag $infra_tag: cannot confirm its commit is on main"
        touch "$on_main"
      fi
    fi
    if ! "$PROD_DIR/deploy-infra.sh" >>"$LOG" 2>&1; then
      die "infra layer converge failed (see $LOG) — channel deploys need postgres/keycloak/caddy up"
    fi
  elif [ ! -f "$PROD_DIR/compose.infra.yml" ]; then
    log "split box: /opt/collective not populated yet — a channel deploy below will install the release scripts"
  fi
fi

# --- restore-first hold (#519) ------------------------------------------------
# A box stood up as a restore target (awaiting_restore in tfvars → cloud-init
# drops this marker) converges its INFRA layer above but holds all channel
# deploys: a channel gateway cannot boot against an empty cluster (no realms —
# the catch-#5 deadlock), and half-deployed channels thrashing against it just
# churn and page. restore.sh clears the marker on success; the next tick
# deploys both channels against the restored data.
if [ -f /var/lib/collective/awaiting-restore ]; then
  log "awaiting restore — infra layer is up; channel deploys held until restore.sh clears /var/lib/collective/awaiting-restore"
  exit 0
fi

# --- c0 kill-switch (runs on every tick, before the version gate) ------------
# Operator: aws ssm put-parameter --name /collective/prod/C0_SUSPENDED \
#             --value true --overwrite   (or false to restore)
# Box picks it up within 5 minutes without SSH or a redeploy.
#
# Fail-safe: an empty response (SSM unreachable OR parameter not set) leaves
# the current suspension state unchanged so a transient network blip cannot
# accidentally reopen a suspended collective.
C0_SUSPENDED_RAW=$(ssm "$BOX_SSM_PREFIX" C0_SUSPENDED || true)
SUSPENSION_SENTINEL="/etc/collective/c0-suspended"
if [ "$C0_SUSPENDED_RAW" = "true" ] && [ ! -f "$SUSPENSION_SENTINEL" ]; then
  log "C0_SUSPENDED=true — activating kill switch"
  "$PROD_DIR/suspend-c0.sh" suspend
elif [ "$C0_SUSPENDED_RAW" = "false" ] && [ -f "$SUSPENSION_SENTINEL" ]; then
  log "C0_SUSPENDED=false — restoring c0"
  "$PROD_DIR/suspend-c0.sh" resume
fi
C0_SUSPENDED="${C0_SUSPENDED_RAW:-false}"

# BOX_ENV_FILE carries box/infra-level declared inputs (INSTALLATION_DOMAIN,
# demo passwords) that gen-realms.sh needs — these are NOT channel-scoped
# (Keycloak + its realms are the shared infra layer, S2). This is distinct
# from a channel's OWN /etc/collective/<channel>.env (app config, its own DB).
# Finalizing this box-level file's exact wiring for a real cutover box is
# Phase D's job (out of scope here — local + unit only, no real box).
BOX_ENV_FILE="${COLLECTIVE_BOX_ENV_FILE:-/etc/collective/env}"

CLEANUP_DIRS=()
trap 'rm -rf "${CLEANUP_DIRS[@]:-}"; rm -f "${COLLECTIVE_AUTOUPDATE_SELF:-}"' EXIT

# deploy_channel CHANNEL DESIRED CURRENT — download CHANNEL's desired release
# tarball, refresh the on-box scripts, and run `deploy.sh --channel CHANNEL`.
# NOTE (documented limitation, not a Phase-D matter): the on-box script
# directory ($PROD_DIR) is shared, so if both channels drift in the same tick
# the later channel's tarball wins the shared deploy.sh/render-config.sh/etc
# content. deploy.sh's own contract (ADR-0076: "versioned with the release it
# deploys, forward + one-version-back compatible") is what makes this safe —
# it is the same tension a single-channel box already had across ticks.
deploy_channel() {
  local channel="$1" desired="$2" current="$3"

  local gh_token; gh_token=$(ssm "$BOX_SSM_PREFIX" GITHUB_DEPLOY_TOKEN || true)
  [ -z "$gh_token" ] && die "[$channel] GITHUB_DEPLOY_TOKEN not in SSM"

  local tmpdir; tmpdir=$(mktemp -d); CLEANUP_DIRS+=("$tmpdir")

  # From the first signed release on, deploy only what the manifest names: the
  # scripts come from its commit and the images from its digests.
  local ref
  if release_needs_manifest "$desired"; then
    if ! ensure_manifest "$desired"; then
      log "[$channel] ERROR: no verified release manifest for $desired — not deploying it"
      return 1
    fi
    if ! confirm_branch "$channel" "$desired"; then
      log "[$channel] ERROR: cannot confirm the commit of $desired is on a release branch — not deploying it"
      return 1
    fi
    ref=$(jq -r .commit "$(release_manifest_file "$desired")")
  else
    ref=$(release_unsigned_commit "$desired")
    log "[$channel] $desired predates release manifests — deploying commit $ref"
  fi

  log "[$channel] Downloading release tarball for $desired"
  curl -fsSL \
    -H "Authorization: Bearer $gh_token" \
    -H "Accept: application/vnd.github.v3.tarball" \
    "https://api.github.com/repos/$REPO/tarball/$ref" \
    -o "$tmpdir/release.tar.gz"

  mkdir -p "$tmpdir/extract"
  tar -xzf "$tmpdir/release.tar.gz" -C "$tmpdir/extract"
  local top src
  top=$(ls "$tmpdir/extract")
  src="$tmpdir/extract/$top/infra/prod"
  [ -d "$src" ] || die "[$channel] infra/prod not found in release tarball"

  # Scripts-only-move-FORWARD guard (#519 rehearsal catch #4). The on-box
  # scripts are BOX machinery, decoupled from any one channel's image tag: a
  # channel deploying an OLDER release must get that release's IMAGES but keep
  # the newer scripts. Without this, a fresh split box converging its prod
  # channel to a pre-split tag overwrote /opt/collective with pre-split
  # scripts — including this very file — and lobotomized itself into a legacy
  # single-stack deploy loop. Same string comparison as the rollback detection
  # below (fine while versions stay 0.x.y; revisit at v0.10).
  local scripts_version
  scripts_version=$(cat "$PROD_DIR/SCRIPTS_VERSION" 2>/dev/null || echo "")
  if [ -n "$scripts_version" ] && [[ "$desired" < "$scripts_version" ]]; then
    log "[$channel] keeping scripts $scripts_version ($desired is older) — deploying $desired images only"
  else
    cp -r "$src"/. "$PROD_DIR/"
    chmod +x "$PROD_DIR"/*.sh
    echo "$desired" > "$PROD_DIR/SCRIPTS_VERSION"
  fi

  # /etc/collective/env is docker-compose env-file format (not bash-sourceable).
  # Read the specific variables gen-realms.sh needs from the shell env. `|| true`
  # on every read: a grep miss exits 1, and under `set -euo pipefail` that kills
  # the script mid-read — before the checks below ever run (this silently
  # bricked a no-demo box: status=1, no `die`, no log). With `|| true` a missing
  # line yields empty, so required vars reach their explicit `die` and optional
  # ones (the demo passwords) degrade to empty, which gen-realms.sh tolerates.
  local installation_domain
  installation_domain=$(grep -m1 '^INSTALLATION_DOMAIN=' "$BOX_ENV_FILE" | cut -d= -f2- || true)
  [ -z "$installation_domain" ] && die "[$channel] INSTALLATION_DOMAIN not set in $BOX_ENV_FILE"
  export INSTALLATION_DOMAIN="$installation_domain"

  export COLLECTIVE_COMPOSE_OVERLAY
  COLLECTIVE_COMPOSE_OVERLAY=$(grep -m1 '^COLLECTIVE_COMPOSE_OVERLAY=' "$BOX_ENV_FILE" | cut -d= -f2- || true)

  # Demo-seed persona passwords — only present if gen-secrets.sh included them.
  # gen-realms.sh uses them to inject demo users into the c0 realm at import time.
  export DEMO_KAI_PASSWORD DEMO_NOOR_PASSWORD DEMO_SAM_PASSWORD \
         DEMO_PRIYA_PASSWORD DEMO_MARCUS_PASSWORD DEMO_JO_PASSWORD
  DEMO_KAI_PASSWORD=$(grep -m1 '^DEMO_KAI_PASSWORD=' "$BOX_ENV_FILE" | cut -d= -f2- || true)
  DEMO_NOOR_PASSWORD=$(grep -m1 '^DEMO_NOOR_PASSWORD=' "$BOX_ENV_FILE" | cut -d= -f2- || true)
  DEMO_SAM_PASSWORD=$(grep -m1 '^DEMO_SAM_PASSWORD=' "$BOX_ENV_FILE" | cut -d= -f2- || true)
  DEMO_PRIYA_PASSWORD=$(grep -m1 '^DEMO_PRIYA_PASSWORD=' "$BOX_ENV_FILE" | cut -d= -f2- || true)
  DEMO_MARCUS_PASSWORD=$(grep -m1 '^DEMO_MARCUS_PASSWORD=' "$BOX_ENV_FILE" | cut -d= -f2- || true)
  DEMO_JO_PASSWORD=$(grep -m1 '^DEMO_JO_PASSWORD=' "$BOX_ENV_FILE" | cut -d= -f2- || true)

  "$PROD_DIR/gen-realms.sh"

  # Determine if this is a downgrade (rollback) for THIS channel.
  local rollback_flag=""
  if [ "$current" != "none" ] && [[ "$current" > "$desired" ]]; then
    rollback_flag="--rollback"
  fi

  log "[$channel] Running deploy.sh --channel $channel $rollback_flag $desired"
  # Explicit status check — NOT a bare call. The caller invokes deploy_channel
  # inside an `if` (channel isolation), which suppresses set -e in this whole
  # function body: a bare failing call would fall through to the success log.
  if ! "$PROD_DIR/deploy.sh" --channel "$channel" $rollback_flag "$desired"; then
    log "[$channel] ERROR: deploy.sh --channel $channel $desired failed"
    return 1
  fi

  # deploy.sh copies infra/prod from the release tarball, which resets
  # caddy/c0-routes.conf to the active version. Re-enforce the kill switch on
  # the edge channel (where c0 lives, see the BOX_SSM_PREFIX note above) if it
  # was active, so the suspension survives the deployment.
  if [ "$channel" = edge ] && [ "$C0_SUSPENDED" = "true" ]; then
    log "[$channel] Re-enforcing c0 suspension post-deployment"
    "$PROD_DIR/suspend-c0.sh" suspend
  fi

  log "[$channel] Deployed $desired (VERSION updated by deploy.sh)"
}

# --- converge both channels (ADR-0163 S3) ------------------------------------
# Each channel's DESIRED_VERSION and VERSION marker are entirely independent —
# a channel that hasn't drifted this tick is untouched; the other's deploy
# never runs `docker compose` against it (deploy.sh's channel-agreement
# assertion + S2's render-config fail-closed both stand in front of that).
ANY_CHANNEL_DEPLOYED=false
for CHANNEL in $CHANNELS; do
  CHANNEL_PREFIX="/collective/$CHANNEL"
  CHANNEL_VERSION_FILE="$PROD_DIR/$CHANNEL.VERSION"

  DESIRED=$(ssm "$CHANNEL_PREFIX" DESIRED_VERSION || true)
  if [ -z "$DESIRED" ]; then
    log "[$CHANNEL] DESIRED_VERSION not set — nothing to do"
    continue
  fi

  # Prod pre-release rejection (ADR-0163 S3 guard #1) — checked HERE, before
  # ever downloading/calling deploy.sh; deploy.sh re-checks (defense in depth).
  if [ "$CHANNEL" = prod ] && is_prerelease_tag "$DESIRED"; then
    log "[$CHANNEL] ERROR: refusing pre-release DESIRED_VERSION=$DESIRED on the prod channel (edge only) — leaving prod as-is"
    continue
  fi

  declare -F is_release_version >/dev/null || die "release-lib.sh not found in $PROD_DIR"
  if ! is_release_version "$DESIRED"; then
    log "[$CHANNEL] ERROR: DESIRED_VERSION is not a release version (vX.Y.Z or vX.Y.Z-rc.N) — ignoring it"
    continue
  fi

  CURRENT=$(cat "$CHANNEL_VERSION_FILE" 2>/dev/null || echo "none")
  if [ "$CURRENT" = "$DESIRED" ]; then
    continue
  fi

  log "[$CHANNEL] Update: $CURRENT -> $DESIRED"
  # Channel isolation (#519 rehearsal catch #6): one channel's deploy failure
  # (e.g. its verify gate) must never abort the tick before the OTHER channel
  # converges — under set -e a bare call here did exactly that, so a failing
  # prod verify silently starved edge of ever deploying. Failure is logged and
  # retried next tick; the loop continues.
  if deploy_channel "$CHANNEL" "$DESIRED" "$CURRENT"; then
    ANY_CHANNEL_DEPLOYED=true
  else
    log "[$CHANNEL] ERROR: deploy of $DESIRED failed (see above) — will retry next tick; continuing to the next channel"
  fi
done

# Tenant convergence is not channel-scoped (ADR-0112 manifest → collectives
# rows/realms, shared infra). A channel deploy above already ran provision.sh
# as part of its own rollout, so record the marker directly (avoids an
# immediately-redundant provision.sh run below). When NO channel deployed this
# tick, fall through to the hash-gated fast path — the "manifest changed, no
# version bump" case (SSM manifest edit alone) — which is a safe no-op when
# nothing changed.
if [ "$ANY_CHANNEL_DEPLOYED" = true ]; then
  write_manifest_marker
else
  reconcile_manifest_if_changed
fi
