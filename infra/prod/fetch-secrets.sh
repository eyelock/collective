#!/usr/bin/env bash
# Collective — boot-trust secret fetch shim (ADR-0101).
#
# Populates the ADR-0076 env-file (/etc/collective/env) and the signing-PEM
# key-file from a SWAPPABLE secret source, then exits. deploy.sh runs this BEFORE
# `compose up`. The application reads plain env from the env-file and never learns
# which source filled it — SECRET_SOURCE is the portability escape hatch (the
# direct analogue of ADR-0083's provider variable).
#
#   SECRET_SOURCE=file  (default)  The env-file + pem-file are already on the box,
#                                  hand-populated / escrowed (Hetzner, local). This
#                                  shim only VALIDATES they are present and 0600.
#   SECRET_SOURCE=ssm              Fetch SecureString params under SSM_PREFIX with
#                                  KMS decryption — via the box's IAM instance role
#                                  (ADR-0101), no bootstrap secret on disk — write
#                                  the env-file (0600), and materialize the
#                                  multi-line COLLECTIVE_SIGNING_KEY_PEM to PEM_FILE.
#
# A docker env_file holds single-line KEY=value only, so the multi-line PEM is
# split out to PEM_FILE; deploy.sh exports it before `up` and the prod compose
# interpolates it into gateway + notifier (mirrors the acceptance overlay).
#
# Layouts (ADR-0163, #519). ENV_LAYOUT selects the on-disk shape:
#   single (default)  the legacy one-file shape: everything in ENV_FILE.
#   split             the three-layer box's four-file shape, mirroring the
#                     two-channel drill's proven step-3 assembly:
#                       $ENV_DIR/env        box level: INSTALLATION_DOMAIN,
#                                           DEMO_* (gen-realms/autoupdate)
#                       $ENV_DIR/infra.env  postgres/keycloak/caddy + PGBACKREST_*
#                                           + the infra layer's image pin
#                       $ENV_DIR/prod.env   prod channel INPUT keys (c1, collective_prod)
#                       $ENV_DIR/edge.env   edge channel INPUT keys (c0, collective_edge)
#                                           + DEMO_* (seed.sh logs in as the personas)
#                     Channel files carry INPUT keys only — the canonical block
#                     (issuer, public URLs, OIDC) is derived per deploy by
#                     render-config.sh --channel --merge (#241), which also
#                     fail-closes on the DB name.
#
# Split layout only, all optional; without them the files are as they always
# were (docs/runbooks/change/separate-channels.md has the order):
#   DB_ROLES=split          each channel and Keycloak log in as their own role,
#                           with PROD_DB_PASSWORD, PROD_DB_OWNER_PASSWORD,
#                           EDGE_DB_PASSWORD, EDGE_DB_OWNER_PASSWORD and
#                           KEYCLOAK_DB_PASSWORD (postgres/setup-roles.sh)
#   CHANNEL_NETWORKS=split  each channel on its own network
#   EDGE_COLLECTIVE_ROOT_KEY, EDGE_COLLECTIVE_SIGNING_KEY_PEM
#                           the edge channel's own keys; prod keeps the
#                           unprefixed ones
#
# Env knobs:
#   SECRET_SOURCE   file | ssm                 (default: file)
#   ENV_LAYOUT      single | split             (default: single)
#   ENV_FILE        env-file path (single)     (default: /etc/collective/env)
#   ENV_DIR         env-file dir (split)       (default: /etc/collective)
#   PEM_FILE        signing-PEM key-file path  (default: /etc/collective/collective-signing.pem)
#   SSM_PREFIX      SSM path prefix            (default: /collective/prod)
#   AWS_REGION      region for the CLI         (default: from IMDSv2, then CLI config)
# Split-layout inputs (non-secret, from cloud-init / the operator):
#   INSTALLATION_DOMAIN               required — e.g. collectives.eyelock.net
#   CADDY_ACME_EMAIL                  required — Let's Encrypt contact
#   COLLECTIVE_SLUGS                  default "c0 c1"
#   COLLECTIVE_INFRA_COMPOSE_OVERLAY  default "/opt/collective/compose.infra.box.yml"
set -euo pipefail

SECRET_SOURCE="${SECRET_SOURCE:-file}"
ENV_LAYOUT="${ENV_LAYOUT:-single}"
ENV_FILE="${ENV_FILE:-/etc/collective/env}"
ENV_DIR="${ENV_DIR:-/etc/collective}"
PEM_FILE="${PEM_FILE:-/etc/collective/collective-signing.pem}"
SSM_PREFIX="${SSM_PREFIX:-/collective/prod}"
PEM_VAR="COLLECTIVE_SIGNING_KEY_PEM"

log()  { printf '  %s\n' "$*"; }
step() { printf '\n==> %s\n' "$*"; }
die()  { printf '\nFETCH-SECRETS ABORTED: %s\n' "$*" >&2; exit 1; }

# IMDSv2 region lookup — only used in ssm mode when AWS_REGION is unset. The box
# is EC2; the CLI does not always infer region for SSM from metadata, so we ask.
imds_region() {
  local tok
  tok="$(curl -sS -X PUT "http://169.254.169.254/latest/api/token" \
    -H "X-aws-ec2-metadata-token-ttl-seconds: 60" 2>/dev/null)" || return 1
  curl -sS -H "X-aws-ec2-metadata-token: $tok" \
    "http://169.254.169.254/latest/meta-data/placement/region" 2>/dev/null
}

fetch_file() {
  # Nothing to fetch — validate the operator-placed files and lock perms down.
  [ -f "$ENV_FILE" ] || die "SECRET_SOURCE=file but env-file missing at $ENV_FILE — hand-populate it from infra/prod/env.example (mode 0600)."
  log "env-file present: $ENV_FILE"
  chmod 600 "$ENV_FILE" 2>/dev/null || true
  if [ -f "$PEM_FILE" ]; then
    log "signing PEM present: $PEM_FILE"
    chmod 600 "$PEM_FILE" 2>/dev/null || true
  else
    log "NOTE: no PEM at $PEM_FILE — gateway/notifier require COLLECTIVE_SIGNING_KEY_PEM (ADR-0071); place it (0600) or the deploy aborts at health."
  fi
}

fetch_ssm() {
  command -v aws >/dev/null 2>&1 || die "SECRET_SOURCE=ssm needs the AWS CLI on the box."
  command -v jq  >/dev/null 2>&1 || die "SECRET_SOURCE=ssm needs jq on the box."

  local region="${AWS_REGION:-}"
  if [ -z "$region" ]; then region="$(imds_region || true)"; fi
  local region_flag=(); [ -n "$region" ] && region_flag=(--region "$region")

  step "Fetching SecureString params under $SSM_PREFIX (KMS-decrypted via the instance role)"
  local params_json
  params_json="$(aws ssm get-parameters-by-path \
    --path "$SSM_PREFIX" --with-decryption \
    "${region_flag[@]}" --output json)" \
    || die "ssm get-parameters-by-path failed — check the box's instance role (ADR-0101 grants GetParametersByPath + kms:Decrypt on $SSM_PREFIX only)."

  local count
  count="$(printf '%s' "$params_json" | jq '.Parameters | length')"
  [ "$count" -gt 0 ] || die "no parameters under $SSM_PREFIX — did 'tofu apply' seed them (enable_ssm = true)?"
  log "fetched $count parameter(s)"

  # Env-file: every single-line var EXCEPT the PEM. Born 0600 via umask. jq keeps
  # each value verbatim; docker env_file treats the whole RHS literally (no shell
  # parsing), so values are written unquoted.
  umask 077
  local tmp_env; tmp_env="$(mktemp)"
  printf '# Generated by fetch-secrets.sh from SSM %s — do not edit by hand.\n' "$SSM_PREFIX" > "$tmp_env"
  printf '%s' "$params_json" \
    | jq -r --arg pem "$PEM_VAR" '
        .Parameters[]
        | (.Name | split("/") | last) as $var
        | select($var != $pem and $var != "EDGE_" + $pem)
        | "\($var)=\(.Value)"' \
    >> "$tmp_env"
  mv "$tmp_env" "$ENV_FILE"; chmod 600 "$ENV_FILE"
  log "wrote $ENV_FILE (0600)"

  # PEM: fetched on its own so its newlines survive (a by-path/@tsv read would
  # escape them). --output text preserves the multi-line value exactly.
  local pem
  if pem="$(aws ssm get-parameter --name "$SSM_PREFIX/$PEM_VAR" --with-decryption \
            "${region_flag[@]}" --query 'Parameter.Value' --output text 2>/dev/null)" \
     && [ -n "$pem" ]; then
    printf '%s\n' "$pem" > "$PEM_FILE"; chmod 600 "$PEM_FILE"
    log "wrote $PEM_FILE (0600)"
  else
    log "NOTE: no $PEM_VAR under $SSM_PREFIX — gateway/notifier require it (ADR-0071)."
  fi
}

# --- split layout (ADR-0163, #519) -------------------------------------------

# validate_file_split — file mode: the operator (or a previous ssm run) placed
# the four files; assert presence + lock perms, same contract as fetch_file.
validate_file_split() {
  local f
  for f in env infra.env prod.env edge.env; do
    [ -f "$ENV_DIR/$f" ] || die "SECRET_SOURCE=file + ENV_LAYOUT=split but $ENV_DIR/$f is missing — assemble it (see the split key map in this header) or run with SECRET_SOURCE=ssm."
    chmod 600 "$ENV_DIR/$f" 2>/dev/null || true
    log "present: $ENV_DIR/$f"
  done
  if [ -f "$PEM_FILE" ]; then
    chmod 600 "$PEM_FILE" 2>/dev/null || true
    log "signing PEM present: $PEM_FILE"
  else
    log "NOTE: no PEM at $PEM_FILE — gateway/notifier require COLLECTIVE_SIGNING_KEY_PEM (ADR-0071)."
  fi
}

fetch_ssm_split() {
  command -v aws >/dev/null 2>&1 || die "SECRET_SOURCE=ssm needs the AWS CLI on the box."
  command -v jq  >/dev/null 2>&1 || die "SECRET_SOURCE=ssm needs jq on the box."
  [ -n "${INSTALLATION_DOMAIN:-}" ] || die "ENV_LAYOUT=split needs INSTALLATION_DOMAIN (cloud-init passes the box's base domain)."
  [ -n "${CADDY_ACME_EMAIL:-}" ]    || die "ENV_LAYOUT=split needs CADDY_ACME_EMAIL."
  local slugs="${COLLECTIVE_SLUGS:-c0 c1}"
  local infra_overlay="${COLLECTIVE_INFRA_COMPOSE_OVERLAY:-/opt/collective/compose.infra.box.yml}"

  local region="${AWS_REGION:-}"
  if [ -z "$region" ]; then region="$(imds_region || true)"; fi
  local region_flag=(); [ -n "$region" ] && region_flag=(--region "$region")

  step "Fetching SecureString params under $SSM_PREFIX (split layout)"
  local params_json
  params_json="$(aws ssm get-parameters-by-path \
    --path "$SSM_PREFIX" --with-decryption \
    "${region_flag[@]}" --output json)" \
    || die "ssm get-parameters-by-path failed — check the box's instance role (ADR-0101)."
  local count
  count="$(printf '%s' "$params_json" | jq '.Parameters | length')"
  [ "$count" -gt 0 ] || die "no parameters under $SSM_PREFIX — did gen-secrets.sh seed them?"
  log "fetched $count parameter(s)"

  # p KEY — one param's value, empty if absent. req KEY — same but dies if absent.
  p()   { printf '%s' "$params_json" | jq -r --arg k "$1" '.Parameters[] | select((.Name | split("/") | last) == $k) | .Value' | head -1; }
  req() { local v; v="$(p "$1")"; [ -n "$v" ] || die "required SSM param $SSM_PREFIX/$1 is missing"; printf '%s' "$v"; }

  local pg_pass kc_pass root_key prov_sec ai_key ai_model slack smtp alert_arn tag announce_token announce_token_edge
  pg_pass="$(req POSTGRES_PASSWORD)"
  kc_pass="$(req KEYCLOAK_ADMIN_PASSWORD)"
  root_key="$(req COLLECTIVE_ROOT_KEY)"
  prov_sec="$(req COLLECTIVE_PROVISIONER_SECRET)"
  ai_key="$(p ANTHROPIC_API_KEY)"
  ai_model="$(p ANTHROPIC_MODEL)"; [ -n "$ai_model" ] || ai_model="claude-sonnet-4-6"
  slack="$(p SLACK_BOT_TOKEN)"
  smtp="$(p SMTP_HOST)"
  alert_arn="$(p ALERT_TOPIC_ARN)"
  announce_token="$(p RELEASE_ANNOUNCE_TOKEN)"
  announce_token_edge="$(p RELEASE_ANNOUNCE_TOKEN_EDGE)"
  # The infra layer's postgres image pin: the prod channel's release tag at
  # bootstrap time. Deliberately a snapshot, not a live coupling — the infra
  # layer upgrades on its own cadence (edit infra.env + rerun deploy-infra.sh).
  tag="$(req DESIRED_VERSION)"

  local db_roles channel_networks edge_root_key k
  db_roles="$(p DB_ROLES)"
  channel_networks="$(p CHANNEL_NETWORKS)"
  edge_root_key="$(p EDGE_COLLECTIVE_ROOT_KEY)"
  case "$db_roles" in ''|split) ;; *) die "$SSM_PREFIX/DB_ROLES must be 'split' or absent" ;; esac
  case "$channel_networks" in ''|split) ;; *) die "$SSM_PREFIX/CHANNEL_NETWORKS must be 'split' or absent" ;; esac
  if [ "$db_roles" = split ]; then
    for k in PROD_DB_PASSWORD PROD_DB_OWNER_PASSWORD EDGE_DB_PASSWORD EDGE_DB_OWNER_PASSWORD KEYCLOAK_DB_PASSWORD; do
      req "$k" >/dev/null
    done
  fi

  umask 077
  mkdir -p "$ENV_DIR"

  # --- box-level env: what autoupdate.sh + gen-realms.sh read ---------------
  local tmp; tmp="$(mktemp)"
  {
    printf '# Generated by fetch-secrets.sh (split layout) from SSM %s — do not edit by hand.\n' "$SSM_PREFIX"
    printf 'INSTALLATION_DOMAIN=%s\n' "$INSTALLATION_DOMAIN"
    printf 'COLLECTIVE_COMPOSE_OVERLAY=%s\n' "${COLLECTIVE_COMPOSE_OVERLAY:-}"
    for who in KAI NOOR SAM PRIYA MARCUS JO; do
      printf 'DEMO_%s_PASSWORD=%s\n' "$who" "$(p "DEMO_${who}_PASSWORD")"
    done
  } > "$tmp"
  mv "$tmp" "$ENV_DIR/env"; chmod 600 "$ENV_DIR/env"
  log "wrote $ENV_DIR/env (0600)"

  # --- infra.env: compose.infra.yml + box overlay + restore/backup tooling --
  tmp="$(mktemp)"
  {
    printf '# Generated by fetch-secrets.sh (split layout) from SSM %s — do not edit by hand.\n' "$SSM_PREFIX"
    printf 'POSTGRES_PASSWORD=%s\n' "$pg_pass"
    printf 'KEYCLOAK_ADMIN=admin\n'
    printf 'KEYCLOAK_ADMIN_PASSWORD=%s\n' "$kc_pass"
    printf 'CADDY_ACME_EMAIL=%s\n' "$CADDY_ACME_EMAIL"
    printf 'INFRA_ENV_FILE=%s/infra.env\n' "$ENV_DIR"
    printf 'COLLECTIVE_INFRA_COMPOSE_OVERLAY=%s\n' "$infra_overlay"
    printf 'COLLECTIVE_IMAGE_PREFIX=ghcr.io/eyelock/collective-\n'
    printf 'COLLECTIVE_IMAGE_TAG=%s\n' "$tag"
    # Every PGBACKREST_* param rides here verbatim (repo config + cipher).
    printf '%s' "$params_json" | jq -r '
      .Parameters[]
      | (.Name | split("/") | last) as $var
      | select($var | startswith("PGBACKREST_"))
      | "\($var)=\(.Value)"'
    # Database role passwords, for postgres/setup-roles.sh, whenever set.
    for k in PROD_DB_PASSWORD PROD_DB_OWNER_PASSWORD EDGE_DB_PASSWORD EDGE_DB_OWNER_PASSWORD KEYCLOAK_DB_PASSWORD; do
      if [ -n "$(p "$k")" ]; then printf '%s=%s\n' "$k" "$(p "$k")"; fi
    done
    if [ "$db_roles" = split ]; then
      printf 'KC_DB_USERNAME=keycloak_app\n'
      printf 'KC_DB_PASSWORD=%s\n' "$(p KEYCLOAK_DB_PASSWORD)"
    fi
    if [ "$channel_networks" = split ]; then printf 'CHANNEL_NETWORKS=split\n'; fi
  } > "$tmp"
  mv "$tmp" "$ENV_DIR/infra.env"; chmod 600 "$ENV_DIR/infra.env"
  log "wrote $ENV_DIR/infra.env (0600)"

  # --- channel env-files: INPUT keys only (render-config derives the rest) --
  local ch slug db upper db_url migrate_url ch_root_key
  for ch in prod edge; do
    if [ "$ch" = prod ]; then slug=c1; else slug=c0; fi
    db="collective_$ch"
    upper="$(printf '%s' "$ch" | tr '[:lower:]' '[:upper:]')"
    db_url="postgres://collective:$pg_pass@postgres:5432/$db?sslmode=disable"
    migrate_url=""
    if [ "$db_roles" = split ]; then
      db_url="postgres://${db}_app:$(p "${upper}_DB_PASSWORD")@postgres:5432/$db?sslmode=disable"
      migrate_url="postgres://${db}_owner:$(p "${upper}_DB_OWNER_PASSWORD")@postgres:5432/$db?sslmode=disable"
    fi
    ch_root_key="$root_key"
    if [ "$ch" = edge ] && [ -n "$edge_root_key" ]; then ch_root_key="$edge_root_key"; fi
    tmp="$(mktemp)"
    {
      printf '# Generated by fetch-secrets.sh (split layout) from SSM %s — do not edit by hand.\n' "$SSM_PREFIX"
      printf '# INPUT keys only; deploy.sh runs render-config.sh --channel %s --merge for the canonical block.\n' "$ch"
      printf 'INSTALLATION_DOMAIN=%s\n' "$INSTALLATION_DOMAIN"
      printf 'PRIMARY_SLUG=%s\n' "$slug"
      printf 'COLLECTIVE_SLUGS=%s\n' "$slugs"
      printf 'CHANNEL=%s\n' "$ch"
      printf 'CHANNEL_ENV_FILE=%s/%s.env\n' "$ENV_DIR" "$ch"
      printf 'DATABASE_URL=%s\n' "$db_url"
      if [ -n "$migrate_url" ]; then printf 'MIGRATE_DATABASE_URL=%s\n' "$migrate_url"; fi
      if [ "$channel_networks" = split ]; then printf 'CHANNEL_NETWORK=collective-%s-net\n' "$ch"; fi
      printf 'POSTGRES_PASSWORD=%s\n' "$pg_pass"
      printf 'KEYCLOAK_ADMIN_PASSWORD=%s\n' "$kc_pass"
      printf 'COLLECTIVE_ROOT_KEY=%s\n' "$ch_root_key"
      printf 'COLLECTIVE_PROVISIONER_SECRET=%s\n' "$prov_sec"
      printf 'ANTHROPIC_API_KEY=%s\n' "$ai_key"
      printf 'ANTHROPIC_MODEL=%s\n' "$ai_model"
      printf 'SLACK_BOT_TOKEN=%s\n' "$slack"
      printf 'SMTP_HOST=%s\n' "$smtp"
      printf 'ALERT_TOPIC_ARN=%s\n' "$alert_arn"
      printf 'CADDY_ACME_EMAIL=%s\n' "$CADDY_ACME_EMAIL"
      if [ "$ch" = prod ]; then
        # ADR-0143/0169: stable-release forum fan-out; empty disables the endpoint (404).
        printf 'RELEASE_ANNOUNCE_TOKEN=%s\n' "$announce_token"
      else
        # seed.sh logs in as ALL demo personas on the seeded (c0/edge) channel.
        for who in KAI NOOR SAM PRIYA MARCUS JO; do
          printf 'DEMO_%s_PASSWORD=%s\n' "$who" "$(p "DEMO_${who}_PASSWORD")"
        done
        # ADR-0169: pre-release forum fan-out on the edge channel; empty disables the endpoint (404).
        printf 'RELEASE_ANNOUNCE_TOKEN=%s\n' "$announce_token_edge"
      fi
    } > "$tmp"
    mv "$tmp" "$ENV_DIR/$ch.env"; chmod 600 "$ENV_DIR/$ch.env"
    log "wrote $ENV_DIR/$ch.env (0600)"
  done

  # PEM: own file, newlines preserved (same as the single layout).
  local pem
  if pem="$(aws ssm get-parameter --name "$SSM_PREFIX/$PEM_VAR" --with-decryption \
            "${region_flag[@]}" --query 'Parameter.Value' --output text 2>/dev/null)" \
     && [ -n "$pem" ]; then
    printf '%s\n' "$pem" > "$PEM_FILE"; chmod 600 "$PEM_FILE"
    log "wrote $PEM_FILE (0600)"
  else
    log "NOTE: no $PEM_VAR under $SSM_PREFIX — gateway/notifier require it (ADR-0071)."
  fi

  # The edge channel's own PEM, beside the shared one (deploy.sh picks it up).
  local edge_pem_file="${PEM_FILE%.pem}.edge.pem"
  if [ -n "$(p "EDGE_$PEM_VAR")" ]; then
    pem="$(aws ssm get-parameter --name "$SSM_PREFIX/EDGE_$PEM_VAR" --with-decryption \
            "${region_flag[@]}" --query 'Parameter.Value' --output text)" \
      || die "could not read $SSM_PREFIX/EDGE_$PEM_VAR"
    printf '%s\n' "$pem" > "$edge_pem_file"; chmod 600 "$edge_pem_file"
    log "wrote $edge_pem_file (0600)"
  else
    rm -f "$edge_pem_file"
  fi
}

step "Secret source: $SECRET_SOURCE (layout: $ENV_LAYOUT)"
case "$SECRET_SOURCE:$ENV_LAYOUT" in
  file:single) fetch_file ;;
  ssm:single)  fetch_ssm ;;
  file:split)  validate_file_split ;;
  ssm:split)   fetch_ssm_split ;;
  *)           die "unknown SECRET_SOURCE='$SECRET_SOURCE' / ENV_LAYOUT='$ENV_LAYOUT' (expected file|ssm × single|split)." ;;
esac
step "Secrets ready"
