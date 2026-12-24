#!/usr/bin/env bash
# Collective — in-repo, versioned deploy script (ADR-0076 B2 slice 3).
#
# Runs ON THE BOX. Pulls the release's images from GHCR, applies migrations,
# rolls the stack, then polls every service to healthy. Versioned with the
# release it deploys: CI ships this exact file alongside the tag it is running.
#
#   deploy.sh vX.Y.Z                        full deploy: pull -> migrate (goose up) -> up -d -> health
#   deploy.sh vX.Y.Z-rc.N                   same; rc tags rehearse the whole path end to end
#   deploy.sh --rollback vX.Y.Z             redeploy a prior tag WITHOUT migrating
#   deploy.sh --channel prod|edge vX.Y.Z    channel-aware deploy (ADR-0163 S3, see below)
#
# Channel dimension (ADR-0163 S3). The box runs TWO independent app-service
# channels on top of one shared infra layer (S2): prod (project collective-prod,
# database collective_prod) and edge (project collective-edge, database
# collective_edge). --channel selects the channel compose file
# (compose.channel.yml, not compose.yml), the channel's own compose project
# (-p collective-<channel>), its own env-file (/etc/collective/<channel>.env),
# and its own VERSION marker (/opt/collective/<channel>.VERSION) — then runs
# render-config.sh --channel <channel> --merge <env-file> before rollout, so
# S2's fail-closed DB-name check (assert_channel_db) covers the render. A
# channel deploy NEVER touches the infra layer (postgres/keycloak/caddy) — that
# has its own lifecycle; this script assumes infra is already up. Without
# --channel, deploy.sh behaves exactly as before (legacy single-stack mode).
#
# Guard (ADR-0163 S3, "wrong states unrepresentable"): a pre-release tag
# (vX.Y.Z-suffix) can never be deployed on the prod channel — only edge. This
# is suffix-based and branch-agnostic: the tag may be cut from develop or a
# hotfix branch, only the presence of the pre-release suffix matters.
# autoupdate.sh checks the same thing before ever calling this script —
# defense in depth, not a single point of failure.
#
# Migrations are forward-only and one-version backward compatible (ADR-0076):
# "new schema, old code" is always a safe state, so a rollback to the previous
# release needs no down-migration — it simply runs on the newer schema. There is
# no down path here by design.
#
# Migrate runs BEFORE the rollout. If it fails, the script aborts and the
# running stack is left untouched (no `up -d` happens).
#
# Image source: the prod compose file resolves each image from
# COLLECTIVE_IMAGE_PREFIX + <service> + ':' + COLLECTIVE_IMAGE_TAG. This script
# pins both to the GHCR namespace and the release tag. Unset (local acceptance)
# they default to collective-<service>:dev, so the compose file is unchanged for
# the e2e run.
set -euo pipefail

# --- configuration (overridable via env on the box) --------------------------
PROD_DIR="${COLLECTIVE_PROD_DIR:-/opt/collective}"          # holds compose.yml
COMPOSE_OVERLAY="${COLLECTIVE_COMPOSE_OVERLAY:-}"           # e.g. the drill overlay
PEM_FILE="${COLLECTIVE_PEM_FILE:-/etc/collective/collective-signing.pem}"  # multi-line signing PEM
FETCH_SECRETS="${COLLECTIVE_FETCH_SECRETS:-$PROD_DIR/fetch-secrets.sh}"    # ADR-0101 boot shim
RENDER_CONFIG="${COLLECTIVE_RENDER_CONFIG:-$PROD_DIR/render-config.sh}"    # #241 canonical-config source
FETCH_BACKUP_CONFIG="${COLLECTIVE_FETCH_BACKUP_CONFIG:-$PROD_DIR/fetch-backup-config.sh}"  # ADR-0108 repo-config delivery
ENSURE_VOLUMES="${COLLECTIVE_ENSURE_VOLUMES:-$PROD_DIR/ensure-data-volumes.sh}"  # #292/ADR-0130 external-volume bootstrap
PROVISION_VERIFY="${COLLECTIVE_PROVISION_VERIFY:-$PROD_DIR/provision-verify.sh}"  # #241 end-of-deploy gate
SECRET_SOURCE="${SECRET_SOURCE:-file}"                      # file | ssm (ADR-0101)
IMAGE_PREFIX="${COLLECTIVE_IMAGE_PREFIX:-ghcr.io/eyelock/collective-}"
HEALTH_TIMEOUT="${COLLECTIVE_HEALTH_TIMEOUT:-180}"          # seconds per stack
HEALTH_INTERVAL="${COLLECTIVE_HEALTH_INTERVAL:-5}"          # seconds between polls

# Services that report container health (have a healthcheck in compose.yml).
# logger has no HTTP port and no healthcheck — liveness is "process running",
# so it is checked for "running", not "healthy", below.
# caddy has NO healthcheck in compose.yml — it must be checked for "running",
# not "healthy", or the poll waits on it forever and times out cosmetically.
# pgbackrest is DELIBERATELY NOT here (ADR-0108): a broken/unconfigured or
# degraded (archiving-off) backup sidecar must never block or thrash the app
# deploy — that was the v0.5.3 hang. It is checked separately, non-fatally,
# after the app is healthy, and it pages instead of aborting.
HEALTHCHECKED="postgres keycloak registry gateway meter notifier collective-mcp concierge web"
RUNNING_ONLY="logger caddy"

# --- logging (honest, no UUIDs, plain stderr) --------------------------------
log()  { printf '  %s\n' "$*"; }
step() { printf '\n==> %s\n' "$*"; }
ok()   { printf '  OK   %s\n' "$*"; }
fail() { printf '  FAIL %s\n' "$*" >&2; }
die()  { printf '\nDEPLOY ABORTED: %s\n' "$*" >&2; exit 1; }

usage() {
  cat >&2 <<'EOF'
usage:
  deploy.sh <tag>                             full deploy (pull, migrate, up, health-poll)
  deploy.sh --rollback <tag>                  redeploy a prior tag, no migration (forward-only)
  deploy.sh --channel prod|edge <tag>         channel-aware deploy (ADR-0163 S3)
  deploy.sh --channel prod|edge --rollback <tag>
EOF
  exit 2
}

# is_prerelease_tag TAG — true if TAG carries a SemVer pre-release suffix
# (vX.Y.Z-rc.N, vX.Y.Z-beta.1, ...). Suffix-based and branch-agnostic on
# purpose (ADR-0163 S3 guard #1): the tag may be cut from develop or a hotfix
# branch, only the "-" after the numeric core says "not a release".
is_prerelease_tag() {
  case "$1" in
    v[0-9]*.[0-9]*.[0-9]*-*) return 0 ;;
    *) return 1 ;;
  esac
}

# shellcheck source=release-lib.sh
. "$(cd "$(dirname "$0")" && pwd)/release-lib.sh"

# --- argument parsing --------------------------------------------------------
ROLLBACK=false
CHANNEL=""
TAG=""
while [ $# -gt 0 ]; do
  case "$1" in
    --channel) CHANNEL="${2:-}"; shift 2 ;;
    --rollback) ROLLBACK=true; shift ;;
    -h|--help) usage ;;
    -*) die "unknown flag: $1" ;;
    *) TAG="$1"; shift ;;
  esac
done
[ -n "$TAG" ] || usage
if [ -n "$CHANNEL" ]; then
  case "$CHANNEL" in
    prod|edge) ;;
    *) die "unknown channel: $CHANNEL (expected prod|edge)" ;;
  esac
fi

# Prod pre-release rejection (ADR-0163 S3 guard #1) — re-check even though
# autoupdate.sh already checked before calling us; a manual on-box invocation
# must be caught here too.
if [ "$CHANNEL" = prod ] && is_prerelease_tag "$TAG"; then
  die "prod channel rejects pre-release tag '$TAG' — pre-release tags may target the edge channel only (ADR-0163)"
fi

# --- channel-scoped paths (ADR-0163 S3) --------------------------------------
# Without --channel, behaviour is exactly the legacy single-stack shape.
if [ -n "$CHANNEL" ]; then
  COMPOSE_FILE="${COLLECTIVE_COMPOSE_FILE:-$PROD_DIR/compose.channel.yml}"
  COMPOSE_PROJECT="${COLLECTIVE_COMPOSE_PROJECT:-collective-$CHANNEL}"
  ENV_FILE="${COLLECTIVE_ENV_FILE:-/etc/collective/$CHANNEL.env}"
  VERSION_FILE="${COLLECTIVE_VERSION_FILE:-$PROD_DIR/$CHANNEL.VERSION}"
else
  COMPOSE_FILE="${COLLECTIVE_COMPOSE_FILE:-$PROD_DIR/compose.yml}"
  COMPOSE_PROJECT="${COLLECTIVE_COMPOSE_PROJECT:-}"
  ENV_FILE="${COLLECTIVE_ENV_FILE:-/etc/collective/env}"
  VERSION_FILE="${COLLECTIVE_VERSION_FILE:-$PROD_DIR/VERSION}"
fi

# assert_channel_wiring CHANNEL ENV_FILE PROJECT VERSION_FILE — the S3 "wrong
# states unrepresentable" guard (#2/#3): a channel deploy's env-file, compose
# project and VERSION marker must all NAME the same channel. Catches a
# mis-wired invocation (copy-paste in a runbook or systemd unit) BEFORE any
# fetch-secrets/render-config/docker action runs — S2's render-config
# --channel already fail-closes on the DB name; this is the file/project half
# of the same invariant so prod can never migrate or run against edge's state
# (or vice-versa).
assert_channel_wiring() {
  local channel="$1" env_file="$2" project="$3" version_file="$4"
  [ "$(basename "$env_file")" = "$channel.env" ] \
    || die "channel-agreement: env-file '$env_file' is not '$channel.env' — refusing to deploy channel '$channel' against a mismatched env-file (ADR-0163 channel isolation)"
  [ "$project" = "collective-$channel" ] \
    || die "channel-agreement: compose project '$project' is not 'collective-$channel' for channel '$channel' (ADR-0163 channel isolation)"
  [ "$(basename "$version_file")" = "$channel.VERSION" ] \
    || die "channel-agreement: VERSION marker '$version_file' is not '$channel.VERSION' for channel '$channel' (ADR-0163 channel isolation)"
}
if [ -n "$CHANNEL" ]; then
  assert_channel_wiring "$CHANNEL" "$ENV_FILE" "$COMPOSE_PROJECT" "$VERSION_FILE"
fi

# Compose shorthand: file + env-file pinned, plus the image coordinates the
# compose file interpolates. Exported so `docker compose` sees them.
export COLLECTIVE_IMAGE_PREFIX="$IMAGE_PREFIX"
export COLLECTIVE_IMAGE_TAG="$TAG"
# COLLECTIVE_COMPOSE_OVERLAY may hold several space-separated overlay paths,
# layered in order after the base compose file.
COMPOSE_ARGS=(-f "$COMPOSE_FILE")
read -ra _overlays <<<"$COMPOSE_OVERLAY"
for _o in "${_overlays[@]}"; do COMPOSE_ARGS+=(-f "$_o"); done
[ -n "$COMPOSE_PROJECT" ] && COMPOSE_ARGS+=(-p "$COMPOSE_PROJECT")
dc() { docker compose "${COMPOSE_ARGS[@]}" --env-file "$ENV_FILE" "$@"; }

# --- fetch secrets (ADR-0101) ------------------------------------------------
# Populate (ssm) or validate (file) the env-file BEFORE anything reads it. The
# shim is the swappable secret source; the app stays env-only. Then export the
# multi-line signing PEM so compose can interpolate it into gateway+notifier —
# a docker env_file holds single-line KEY=value only, so it can't carry the PEM.
step "Fetch secrets (SECRET_SOURCE=$SECRET_SOURCE)"
if [ -x "$FETCH_SECRETS" ]; then
  SECRET_SOURCE="$SECRET_SOURCE" ENV_FILE="$ENV_FILE" PEM_FILE="$PEM_FILE" "$FETCH_SECRETS"
else
  log "no shim at $FETCH_SECRETS — assuming env-file is already in place at $ENV_FILE"
fi
# The edge channel has its own signing key where one has been set.
if [ "$CHANNEL" = edge ] && [ -f "${PEM_FILE%.pem}.edge.pem" ]; then
  PEM_FILE="${PEM_FILE%.pem}.edge.pem"
fi
if [ -f "$PEM_FILE" ]; then
  COLLECTIVE_SIGNING_KEY_PEM="$(cat "$PEM_FILE")"
  export COLLECTIVE_SIGNING_KEY_PEM
  log "signing PEM loaded from $PEM_FILE (exported for compose interpolation)"
fi

# --- self-heal canonical config (#241) ---------------------------------------
# Re-assert the non-secret, domain-derived config (issuer, public URLs, ports,
# Caddy hosts) from render-config.sh BEFORE the rollout, so a box that booted
# with a stale value (e.g. COLLECTIVE_ISSUER=http://gateway:7100)
# heals itself on the next deploy. Secrets and operator knobs in the
# env-file are preserved untouched; the merge is idempotent, so a healthy box
# sees no change and compose recreates nothing. Skipped (with a note) when the
# script or INSTALLATION_DOMAIN is absent — e.g. the local acceptance run, whose
# env-file is already canonical and carries no domain.
# RC_CHANNEL_ARGS prefixes render-config's channel flag (ADR-0163 S2/S3) — the
# same DB-name fail-closed check (assert_channel_db) fires here on every deploy.
RC_CHANNEL_ARGS=()
[ -n "$CHANNEL" ] && RC_CHANNEL_ARGS=(--channel "$CHANNEL")
if [ -x "$RENDER_CONFIG" ] && grep -q '^INSTALLATION_DOMAIN=' "$ENV_FILE" 2>/dev/null; then
  step "Re-assert canonical config (self-heal)"
  "$RENDER_CONFIG" "${RC_CHANNEL_ARGS[@]}" --diff "$ENV_FILE" 2>/dev/null | sed 's/^/  /' || true   # report only; never abort the deploy
  _healed="$(mktemp)"
  if "$RENDER_CONFIG" "${RC_CHANNEL_ARGS[@]}" --merge "$ENV_FILE" >"$_healed"; then
    cat "$_healed" >"$ENV_FILE"
    chmod 600 "$ENV_FILE"
    rm -f "$_healed"
    ok "canonical config re-asserted from $(basename "$RENDER_CONFIG")"
  else
    rm -f "$_healed"
    die "render-config --merge failed — env-file left unchanged"
  fi
else
  log "skipping config self-heal (no $RENDER_CONFIG or no INSTALLATION_DOMAIN in $ENV_FILE)"
fi

# best-effort page via the ops SNS topic (ADR-0108). Never fails the deploy.
# Resolves the topic ARN from the env-file first (ssm mode writes ALERT_TOPIC_ARN
# there; file mode carries it), then from SSM via the instance role as a fallback.
page() {
  local subject="$1"; shift
  local arn; arn=$(grep -m1 '^ALERT_TOPIC_ARN=' "$ENV_FILE" 2>/dev/null | cut -d= -f2- || true)
  if [ -z "$arn" ] && command -v aws >/dev/null 2>&1; then
    arn=$(aws ssm get-parameter --region "${AWS_DEFAULT_REGION:-us-east-1}" \
      --name "/collective/prod/ALERT_TOPIC_ARN" --query Parameter.Value --output text 2>/dev/null || true)
  fi
  if [ -n "$arn" ] && [ "$arn" != "None" ] && command -v aws >/dev/null 2>&1; then
    aws sns publish --region "${AWS_DEFAULT_REGION:-us-east-1}" \
      --topic-arn "$arn" --subject "$subject" --message "$*" >/dev/null 2>&1 || true
  fi
  printf '  ⚠ PAGE: %s — %s\n' "$subject" "$*" >&2
}

# --- backup repo config delivery (ADR-0108) ----------------------------------
# A file-mode box's cloud-init env carries secrets + declared inputs but NOT the
# pgBackRest repo config (the same delivery gap as DEMO_*, #260). Merge the repo
# config + cipher from SSM into the env-file BEFORE the gate, so archiving turns
# on with a redeploy and never needs a box replace (#241 self-heal). No-op
# off-box (no aws / no params); never fails the deploy — the gate pages if the
# repo is still unconfigured.
if [ -x "$FETCH_BACKUP_CONFIG" ]; then
  step "Backup repo config (self-heal from SSM)"
  ENV_FILE="$ENV_FILE" "$FETCH_BACKUP_CONFIG" \
    || log "backup repo config shim returned non-zero — continuing; the gate will page if the repo is unconfigured"
fi

# --- require the operator secrets the stack cannot run without (fail loud) ----
# Without COLLECTIVE_PROVISIONER_SECRET the gateway boots with login provisioning
# off: partner-invite activation returns 503 while the stack looks green. Assert
# the non-negotiable secrets are present + non-empty AFTER the self-heal merge, so
# a missing secret aborts HERE — and pages — instead of in a member's browser.
# Gated on INSTALLATION_DOMAIN so the local acceptance run
# (no domain, placeholder secrets) is unaffected, matching the self-heal gate.
if grep -q '^INSTALLATION_DOMAIN=' "$ENV_FILE" 2>/dev/null; then
  step "Verify required operator secrets"
  _missing=""
  for _k in COLLECTIVE_ROOT_KEY POSTGRES_PASSWORD KEYCLOAK_ADMIN_PASSWORD COLLECTIVE_PROVISIONER_SECRET; do
    grep -qE "^${_k}=.+" "$ENV_FILE" 2>/dev/null || _missing="$_missing $_k"
  done
  if [ -n "$_missing" ]; then
    page "deploy aborted on $(hostname)" "missing/empty required secret(s) in $ENV_FILE:$_missing — refusing to roll out a stack that can't provision logins"
    die "missing/empty required operator secret(s) in $ENV_FILE:$_missing"
  fi
  ok "required operator secrets present"
fi

# --- backup gate (ADR-0108) --------------------------------------------------
# THE invariant: a box never runs archive_mode=on without a REACHABLE repo.
# Probe S3 with the instance role; enable archiving only when it answers.
# Otherwise the app still comes up — it just doesn't hoard WAL — and we page.
# This makes the disk-fill that crashed prod unreproducible, and keeps an
# unproven backend from wedging the deploy (the v0.5.3 hang).
#
# Reachability MUST be independent of emptiness: a brand-new repo (and the
# Phase-2 DR-restore box) has zero objects, and `aws s3 ls s3://b/pfx/` exits 1
# on an empty prefix — which the old probe read as "unreachable", so a fresh repo
# could NEVER bootstrap archiving (no archive → no backup → prefix stays empty →
# forever degraded). `list-objects-v2 … --max-keys 1` instead exits 0 when the
# prefix is readable (empty or not) and non-zero only on a real auth/network
# fault — which is exactly "reachable". The sidecar then stanza-creates + takes
# the baseline full.
step "Backup gate (pgBackRest repo reachable?)"
COLLECTIVE_ARCHIVE_MODE=off
_bk_type=$(grep -m1   '^PGBACKREST_REPO1_TYPE='      "$ENV_FILE" 2>/dev/null | cut -d= -f2- || true)
_bk_bucket=$(grep -m1 '^PGBACKREST_REPO1_S3_BUCKET=' "$ENV_FILE" 2>/dev/null | cut -d= -f2- || true)
_bk_prefix=$(grep -m1 '^PGBACKREST_REPO1_PATH='      "$ENV_FILE" 2>/dev/null | cut -d= -f2- | sed 's#^/##' || true)
if [ "${COLLECTIVE_ARCHIVE_WRITE:-true}" = "false" ]; then
  # Declared read-only posture (#519: a rehearsal/restore-target box whose IAM
  # can read the repo for restores but never write). The reachability probe
  # below is a READ, so it would pass and flip archiving ON — then every
  # archive-push 403s, WAL hoards, and the sidecar pages. Stay off, quietly:
  # this is configured, not degraded, so no page.
  log "archive write disabled for this box (COLLECTIVE_ARCHIVE_WRITE=false) — WAL archiving stays OFF by design; restores remain available"
elif [ "$_bk_type" = s3 ] && [ -n "$_bk_bucket" ] && command -v aws >/dev/null 2>&1 \
   && aws s3api list-objects-v2 --bucket "$_bk_bucket" --prefix "$_bk_prefix/" --max-keys 1 >/dev/null 2>&1; then
  COLLECTIVE_ARCHIVE_MODE=on
  ok "repo s3://$_bk_bucket/$_bk_prefix reachable — WAL archiving ENABLED"
else
  page "Collective: WAL archiving DISABLED" "pgBackRest S3 repo not configured or unreachable (bucket='$_bk_bucket' type='$_bk_type'). The app is up; backups are NOT running and PITR is unavailable. Configure the repo + redeploy. (ADR-0108 guardrail)"
fi
export COLLECTIVE_ARCHIVE_MODE

# --- preflight ---------------------------------------------------------------
step "Preflight"
[ -f "$COMPOSE_FILE" ] || die "compose file not found at $COMPOSE_FILE"
[ -f "$ENV_FILE" ]     || die "env-file not found at $ENV_FILE (B1 writes it; see deploy-and-rollback.md)"
command -v docker >/dev/null || die "docker not on PATH"
docker compose version >/dev/null 2>&1 || die "docker compose plugin not available"
if $ROLLBACK; then
  log "mode: ROLLBACK to $TAG (forward-only — no migration will run)"
else
  log "mode: deploy $TAG"
fi
log "images: ${IMAGE_PREFIX}<service>:${TAG}"
log "compose: $COMPOSE_FILE"
log "env-file: $ENV_FILE"

# --- ensure durable data volumes (#292 / ADR-0130) ---------------------------
# The durable volumes are `external: true` in compose.yml so compose can NEVER
# recreate or delete them (the "recreate (data will be lost)?" landmine). External
# means compose won't CREATE them either, so do it here — idempotently — BEFORE
# any compose command that mounts one (migrate brings up postgres; then up). On an
# existing box they already exist, so this is a pure no-op that never touches data.
if [ -x "$ENSURE_VOLUMES" ]; then
  step "Ensure durable data volumes"
  COLLECTIVE_COMPOSE_OVERLAY="$COMPOSE_OVERLAY" "$ENSURE_VOLUMES" \
    || die "could not ensure the external data volumes — refusing to roll the stack"
else
  log "no $ENSURE_VOLUMES — assuming the external data volumes already exist"
fi

# --- GHCR login (prod — reads GHCR_TOKEN from SSM; skipped silently in dev) --
# GHCR_TOKEN is a classic PAT with read:packages only (separate from
# GITHUB_DEPLOY_TOKEN which has Contents:Read for tarball downloads).
if command -v aws >/dev/null 2>&1; then
  GHCR_TOKEN=$(aws ssm get-parameter \
    --region "${AWS_DEFAULT_REGION:-us-east-1}" \
    --name "/collective/prod/GHCR_TOKEN" \
    --with-decryption --query Parameter.Value --output text 2>/dev/null || true)
  if [ -n "$GHCR_TOKEN" ]; then
    step "GHCR login"
    echo "$GHCR_TOKEN" | docker login ghcr.io -u x-access-token --password-stdin
    ok "authenticated to ghcr.io"
  fi
fi

# --- pin images (ADR-0188) ---------------------------------------------------
# With a verified manifest stored for TAG, run its digests, not the tag.
if [ -f "$(release_manifest_file "$TAG")" ]; then
  step "Pin images to the release manifest"
  _pin="$(mktemp)"
  trap 'rm -f "${_pin:?}"' EXIT
  _files=("$COMPOSE_FILE")
  for _o in ${_overlays[@]+"${_overlays[@]}"}; do _files+=("$_o"); done
  release_pin_overlay "$TAG" "${_files[@]}" >"$_pin" || die "could not pin the images for $TAG"
  COMPOSE_ARGS+=(-f "$_pin")
  ok "images pinned by digest"
fi

# --- pull --------------------------------------------------------------------
step "Pull images for $TAG"
if ! dc pull; then
  die "image pull failed — nothing changed on the box (the running stack is untouched)"
fi
ok "all images present for $TAG"

# --- migrate (skipped on rollback) -------------------------------------------
# Runs to completion BEFORE any rollout. On failure we abort here, so the old
# stack keeps running against the old schema. The migrate service is a one-shot
# (`goose up`) — `run --rm` gives us its exit code directly.
if $ROLLBACK; then
  step "Migrate — SKIPPED (rollback is forward-only)"
  log "the previous release runs on the newer schema by the standing constraint"
else
  step "Migrate (goose up) — before rollout"
  if ! dc run --rm migrate up; then
    die "migration failed — the running stack was NOT touched (no rollout happened). Fix the migration, then re-run. Down-migrations are never used."
  fi
  ok "schema up to date"
fi

# --- roll the stack ----------------------------------------------------------
step "Roll the stack (up -d)"
# --remove-orphans drops services pruned from compose between releases; the
# migrate one-shot is excluded so `up` doesn't try to keep it running.
if ! dc up -d --remove-orphans --scale migrate=0; then
  die "compose up failed — inspect 'docker compose ps' on the box"
fi
ok "containers (re)created for $TAG"

# --- converge tenants (ADR-0112) ---------------------------------------------
# Reconcile the declared collectives (rows, realms, first owners) to the SSM
# manifest BEFORE the health poll below — not after. On a virgin box Keycloak
# has no realms yet, so a channel's gateway (auth.NewMulti, libs/auth) fails
# closed on JWKS priming and never reports healthy; polling for health first
# meant provisioning (which creates the realm) could never run — a hard
# deadlock every deploy tick (#546). Running convergence here instead breaks
# it: `web`'s depends_on is service_started (not service_healthy, see
# compose.channel.yml), so it and every other just-created container are
# already up when this runs, and the channel's own realm(s) get created while
# gateway is still inside its own JWKS retry-with-backoff window — no gateway
# code change needed, it self-heals via its existing retry / crash / restart-
# unless-stopped loop once the realm exists. Cross-channel races can't happen:
# render-config.sh --channel scopes each channel's OIDC_ISSUER_URLS to the
# realm(s) it actually serves (ADR-0163 §1), so prod's gateway never waits on
# c0's realm (created by edge's own provision.sh) or vice versa.
# Idempotent and self-healing each deploy — a missing collective/owner is
# created, a present one skipped. Skipped on rollback (tenants already exist)
# and degrades with a logged note if the script is absent (partial upgrade) —
# same contract as render-config. Channel mode converges ONLY this channel's
# tenants (#520): provision.sh filters the manifest by the channel rule (c0→
# edge, every other slug→prod), so a channel deploy can never converge the
# other channel's tenants against this channel's database.
PROVISION="${COLLECTIVE_PROVISION:-$PROD_DIR/provision.sh}"
PROVISION_CHANNEL_ARGS=()
[ -n "$CHANNEL" ] && PROVISION_CHANNEL_ARGS=(--channel "$CHANNEL")
if $ROLLBACK; then
  step "Provision tenants — SKIPPED (rollback; tenants already exist)"
elif [ -x "$PROVISION" ]; then
  step "Converge tenants (before health poll — #546)"
  if ! COLLECTIVE_ENV_FILE="$ENV_FILE" "$PROVISION" ${PROVISION_CHANNEL_ARGS[@]+"${PROVISION_CHANNEL_ARGS[@]}"} "$TAG"; then
    die "tenant provisioning failed — the stack is up but tenants are not reconciled (see above)"
  fi
else
  log "no provision script at $PROVISION — skipping tenant convergence"
fi

# --- health poll -------------------------------------------------------------
# Container-native health: a service is "ready" when compose reports it healthy
# (those with a healthcheck) or running (logger, which has no HTTP port). This
# reproduces the boot-order gating already encoded in compose.yml's depends_on.
step "Health poll (timeout ${HEALTH_TIMEOUT}s)"

svc_state() {
  # Prints "<state>:<health>" for a compose service, or "absent" if no container.
  dc ps --format '{{.Service}} {{.State}} {{.Health}}' 2>/dev/null \
    | awk -v s="$1" '$1==s {print $2":"$3; found=1} END{if(!found) print "absent"}'
}

deadline=$(( $(date +%s) + HEALTH_TIMEOUT ))
# Wait only for services that ACTUALLY started under the active compose profiles.
# An overlay may disable services (the DR drill parks caddy + the scanner in an
# inactive profile) — those never get a container, so polling them by the fixed
# lists above would hang the whole timeout on a service that was never meant to
# run. `up -d` already fails hard if an active-profile service can't be created,
# so intersecting the known lists with the containers compose actually made is
# safe: prod (every service active) is unchanged; the drill drops caddy/scanner.
started=" $(dc ps --format '{{.Service}}' 2>/dev/null | xargs || true) "
pending=""
for svc in $HEALTHCHECKED $RUNNING_ONLY; do
  case "$started" in *" $svc "*) pending="$pending $svc" ;; esac
done
pending="$(echo "$pending" | xargs || true)"
while :; do
  still=""
  for svc in $pending; do
    state="$(svc_state "$svc")"
    cstate="${state%%:*}"
    chealth="${state#*:}"
    case " $RUNNING_ONLY " in
      *" $svc "*) [ "$cstate" = "running" ] && continue ;;          # no healthcheck
      *)          [ "$chealth" = "healthy" ] && continue ;;          # healthcheck must pass
    esac
    # Treat a service that has already exited non-zero as a hard failure.
    if [ "$cstate" = "exited" ] || [ "$cstate" = "dead" ]; then
      fail "$svc is $cstate"
      dc logs --tail 40 "$svc" >&2 || true
      die "$svc did not come up — stack left as-is for inspection ('docker compose ps')"
    fi
    still="$still $svc"
  done
  pending="$(echo "$still" | xargs || true)"
  [ -z "$pending" ] && break
  if [ "$(date +%s)" -ge "$deadline" ]; then
    fail "still not ready after ${HEALTH_TIMEOUT}s:$still"
    dc ps >&2 || true
    die "health timeout — stack left running for inspection. Roll back with: deploy.sh --rollback <previous-tag>"
  fi
  log "waiting on:$pending"
  sleep "$HEALTH_INTERVAL"
done

# --- end-to-end verify gate (#241) -------------------------------------------
# A stack can poll "healthy" while critically misconfigured (issuer skew, agents
# unseeded, welcome/concierge dead). The gate asserts the box is actually
# correct end to end — a deploy is not done until it is green. Container health
# above proves liveness; this proves correctness. COLLECTIVE_SKIP_VERIFY=1 is the
# break-glass escape if a verify check is itself the thing that's broken.
if [ "${COLLECTIVE_SKIP_VERIFY:-0}" = "1" ]; then
  step "Verify — SKIPPED (COLLECTIVE_SKIP_VERIFY=1)"
elif [ -x "$PROVISION_VERIFY" ]; then
  step "Verify (end-to-end gate)"
  # COLLECTIVE_CHANNEL + the compose project make the gate split-aware (#520):
  # without -p the gate saw an empty compose project and reported healthy
  # channel services as health='absent'.
  # COLLECTIVE_INGRESS_TLS: explicit pass-through of the box's TLS posture
  # (bootstrap.conf via autoupdate's exported source; #519 catch #10) so the
  # gate's HTTPS-ingress checks accept the internal issuer on a pre-flip box.
  if ! COLLECTIVE_PROD_DIR="$PROD_DIR" COLLECTIVE_COMPOSE_FILE="$COMPOSE_FILE" \
       COLLECTIVE_COMPOSE_OVERLAY="$COMPOSE_OVERLAY" COLLECTIVE_ENV_FILE="$ENV_FILE" \
       COLLECTIVE_CHANNEL="$CHANNEL" COLLECTIVE_COMPOSE_PROJECT="$COMPOSE_PROJECT" \
       COLLECTIVE_INGRESS_TLS="${COLLECTIVE_INGRESS_TLS:-live}" \
       "$PROVISION_VERIFY"; then
    die "verify failed — the stack rolled but is NOT correct (see checks above). Fix the cause and re-run; this deploy is not done until verify is green."
  fi
else
  log "no verify gate at $PROVISION_VERIFY — skipping end-to-end checks"
fi

# --- summary -----------------------------------------------------------------
step "Summary"
dc ps --format 'table {{.Service}}\t{{.State}}\t{{.Health}}\t{{.Image}}'
printf '\n'
if $ROLLBACK; then
  ok "ROLLBACK to $TAG complete — every service healthy + verified"
else
  ok "DEPLOY $TAG complete — every service healthy + verified"
fi

# --- record the deployed version (ADR-0163 S3) -------------------------------
# Written HERE, by the script that actually knows the rollout succeeded — not
# left to the caller (autoupdate.sh writes it too, for its own convergence
# bookkeeping; this write is idempotent so the two never disagree). In channel
# mode this is the channel's own marker (VERSION_FILE was validated against
# CHANNEL by assert_channel_wiring above), so prod and edge track independently.
step "Record deployed version"
mkdir -p "$(dirname "$VERSION_FILE")" 2>/dev/null || true
echo "$TAG" >"$VERSION_FILE"
ok "$VERSION_FILE now reads $TAG"

# --- backups: non-fatal post-check (ADR-0108) --------------------------------
# The app is up and the deploy has succeeded. Now report on the backup sidecar
# WITHOUT gating the deploy. Healthy = stanza created + `pgbackrest check` passed
# + a full taken. In the degraded state (COLLECTIVE_ARCHIVE_MODE=off) the sidecar
# idles unhealthy by design — the backup gate already paged, so report and move
# on. Otherwise wait a bounded window (a fresh repo takes a baseline full), then
# PAGE if it never goes healthy — never abort.
if [ "$COLLECTIVE_ARCHIVE_MODE" = off ]; then
  step "Backups (pgBackRest sidecar) — DEGRADED"
  log "archiving is OFF (repo not proven at the gate above); sidecar idles, already paged. PITR is unavailable until the repo is fixed + redeployed."
else
  step "Backups (pgBackRest sidecar)"
  # The sidecar is a CHANNEL service only in the legacy single-stack shape. In
  # channel mode it lives in the shared infra project (ADR-0163 S2) — polling it
  # through this channel's compose project reads 'absent' forever, wasting the
  # whole window and firing a FALSE page on every channel deploy (both fired on
  # the first gated rc.3 re-rollout, #520). Poll the infra container directly.
  if [ -n "$CHANNEL" ]; then
    _bk_container="${COLLECTIVE_INFRA_PGBACKREST_CONTAINER:-collective-infra-pgbackrest-1}"
    _bk_probe() { docker inspect --format '{{.State.Status}}:{{.State.Health.Status}}' "$_bk_container" 2>/dev/null || printf 'absent'; }
    _bk_where="docker logs $_bk_container"
  else
    _bk_probe() { svc_state pgbackrest; }
    _bk_where="docker logs collective-prod-pgbackrest-1"
  fi
  _bk_deadline=$(( $(date +%s) + 180 ))
  while :; do
    _bk_state="$(_bk_probe)"
    if [ "$_bk_state" = "running:healthy" ]; then
      ok "pgbackrest healthy — archiving proven + a full backup exists"
      break
    fi
    if [ "$(date +%s)" -ge "$_bk_deadline" ]; then
      page "Collective: pgbackrest not healthy" "state=$_bk_state after 180s with archiving ON. Backups may not be running (still taking the baseline full on a fresh repo, or a real fault). PITR unverified — check '$_bk_where'. The app is up regardless. (ADR-0108)"
      break
    fi
    log "waiting on pgbackrest (non-fatal): $_bk_state"
    sleep "$HEALTH_INTERVAL"
  done
fi
