#!/usr/bin/env bash
# Offline tests for render-config.sh (#241). No box, no AWS: the canonical
# emission + merge are pure functions of an env-file. Run: ./render-config.test.sh
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
GEN="$HERE/render-config.sh"
PASS=0; FAIL=0
ok()    { printf '  ok   %s\n' "$*"; PASS=$((PASS+1)); }
bad()   { printf '  FAIL %s\n' "$*" >&2; FAIL=$((FAIL+1)); }
check() { if eval "$2"; then ok "$1"; else bad "$1 — assertion failed: $2"; fi; }

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

# A stale env-file: secrets present, but
# COLLECTIVE_ISSUER points at the INTERNAL gateway url (the bug), and a custom
# ANTHROPIC_MODEL the operator chose (must survive the heal).
STALE="$WORK/env.stale"
cat >"$STALE" <<'EOF'
# Written by cloud-init on first boot.
INSTALLATION_DOMAIN=collectives.eyelock.net
COLLECTIVE_COMPOSE_OVERLAY=/opt/collective/compose.realm-prod.yml
COLLECTIVE_ROOT_KEY=deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef
POSTGRES_PASSWORD=s3cr3t
DATABASE_URL=postgres://collective:s3cr3t@postgres:5432/collective?sslmode=require
KEYCLOAK_ADMIN_PASSWORD=kcs3cr3t
ANTHROPIC_API_KEY=sk-ant-XXXX
ANTHROPIC_MODEL=claude-opus-4-8
CADDY_ACME_EMAIL=dana@example.test
SLACK_BOT_TOKEN=
SMTP_HOST=
COLLECTIVE_ISSUER=http://gateway:7100
GATEWAY_PUBLIC_URL=http://gateway:7100
COLLECTIVE_SEED=true
EOF

# --- emit mode ---------------------------------------------------------------
EMIT="$WORK/emit.out"
INSTALLATION_DOMAIN=collectives.eyelock.net "$GEN" >"$EMIT"
check "emit derives the public issuer from the domain" \
  "grep -qx 'COLLECTIVE_ISSUER=https://c0.collectives.eyelock.net' '$EMIT'"
check "emit forces COLLECTIVE_SEED=false" \
  "grep -qx 'COLLECTIVE_SEED=false' '$EMIT'"
check "emit lists every realm in OIDC_ISSUER_URLS" \
  "grep -q 'OIDC_ISSUER_URLS=https://c0.collectives.eyelock.net/auth/realms/c0,https://c1.collectives.eyelock.net/auth/realms/c1' '$EMIT'"
check "emit owns no secrets" \
  "! grep -qE '^(POSTGRES_PASSWORD|COLLECTIVE_ROOT_KEY|ANTHROPIC_API_KEY|DATABASE_URL)=' '$EMIT'"

# --- diff mode: the stale issuer must be reported ----------------------------
DIFF="$WORK/diff.out"
"$GEN" --diff "$STALE" >"$DIFF"
check "diff flags the stale COLLECTIVE_ISSUER" \
  "grep -q 'COLLECTIVE_ISSUER: http://gateway:7100 -> https://c0.collectives.eyelock.net' '$DIFF'"
check "diff flags the stale GATEWAY_PUBLIC_URL" \
  "grep -q 'GATEWAY_PUBLIC_URL: http://gateway:7100 -> https://c0.collectives.eyelock.net' '$DIFF'"

# --- merge mode: heal the issuer, preserve secrets + knobs -------------------
MERGED="$WORK/env.merged"
"$GEN" --merge "$STALE" >"$MERGED"
check "merge heals COLLECTIVE_ISSUER to the public url" \
  "grep -qx 'COLLECTIVE_ISSUER=https://c0.collectives.eyelock.net' '$MERGED'"
check "merge heals GATEWAY_PUBLIC_URL" \
  "grep -qx 'GATEWAY_PUBLIC_URL=https://c0.collectives.eyelock.net' '$MERGED'"
check "merge re-asserts COLLECTIVE_SEED=false over the stale true" \
  "grep -qx 'COLLECTIVE_SEED=false' '$MERGED' && ! grep -qx 'COLLECTIVE_SEED=true' '$MERGED'"
check "merge preserves the secret root key" \
  "grep -qx 'COLLECTIVE_ROOT_KEY=deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef' '$MERGED'"
check "merge preserves DATABASE_URL (secret-derived, not owned)" \
  "grep -q '^DATABASE_URL=postgres://collective:s3cr3t@' '$MERGED'"
check "merge preserves the operator's ANTHROPIC_MODEL knob" \
  "grep -qx 'ANTHROPIC_MODEL=claude-opus-4-8' '$MERGED'"
check "merge preserves CADDY_ACME_EMAIL knob" \
  "grep -qx 'CADDY_ACME_EMAIL=dana@example.test' '$MERGED'"
check "merge preserves INSTALLATION_DOMAIN declared input" \
  "grep -qx 'INSTALLATION_DOMAIN=collectives.eyelock.net' '$MERGED'"
check "no canonical key appears twice after merge" \
  "[ \$(grep -c '^COLLECTIVE_ISSUER=' '$MERGED') -eq 1 ]"

# --- idempotency: merging the merged file is a byte-for-byte no-op -----------
MERGED2="$WORK/env.merged2"
"$GEN" --merge "$MERGED" >"$MERGED2"
check "merge is idempotent (no env churn on a healthy box)" \
  "diff -q '$MERGED' '$MERGED2' >/dev/null"

# --- a healthy file reports no drift -----------------------------------------
DIFF2="$WORK/diff2.out"
"$GEN" --diff "$MERGED" >"$DIFF2"
check "diff on a healed file reports no drift" \
  "grep -q 'no drift' '$DIFF2'"

# --- an operator secret AFTER the managed block survives --merge --------------
# render-config writes the managed block LAST; a secret appended past it (by
# `tee -a`, or an earlier secret-delivery step) must not be eaten by the next
# heal. Losing COLLECTIVE_PROVISIONER_SECRET this way would boot the gateway
# unprovisioned and break partner-invite activation.
BLK="$WORK/blk.tmp"
INSTALLATION_DOMAIN=collectives.eyelock.net "$GEN" >"$BLK"
POSTBLK="$WORK/env.postblock"
{
  echo "INSTALLATION_DOMAIN=collectives.eyelock.net"
  echo "POSTGRES_PASSWORD=x"
  echo "# >>> collective canonical config — managed by render-config.sh (#241), do not edit >>>"
  cat "$BLK"
  echo "# <<< collective canonical config <<<"
  echo "COLLECTIVE_PROVISIONER_SECRET=postblocksecret32charssssssssss"
} >"$POSTBLK"
PB="$WORK/env.postblock.merged"
"$GEN" --merge "$POSTBLK" >"$PB"
check "merge preserves an operator secret placed AFTER the managed block" \
  "grep -qx 'COLLECTIVE_PROVISIONER_SECRET=postblocksecret32charssssssssss' '$PB'"
check "merge leaves exactly one managed block (no duplication)" \
  "[ \$(grep -c 'managed by render-config.sh' '$PB') -eq 1 ]"
PB2="$WORK/env.postblock.merged2"
"$GEN" --merge "$PB" >"$PB2"
check "post-block secret merge is idempotent" \
  "diff -q '$PB' '$PB2' >/dev/null"

# --- COLLECTIVE_SLUGS override flows through ----------------------------------
THREE="$WORK/env.three"
cat >"$THREE" <<'EOF'
INSTALLATION_DOMAIN=collectives.eyelock.net
COLLECTIVE_SLUGS=c0 c1 c2
POSTGRES_PASSWORD=x
EOF
M3="$WORK/env.three.merged"
"$GEN" --merge "$THREE" >"$M3"
check "COLLECTIVE_SLUGS override widens CADDY_SITE_ADDRESS" \
  "grep -q 'CADDY_SITE_ADDRESS=c0.collectives.eyelock.net, c1.collectives.eyelock.net, c2.collectives.eyelock.net' '$M3'"

# --- channel dimension (ADR-0163 S2) -----------------------------------------
# A correctly-wired prod channel file: DATABASE_URL names collective_prod.
PRODENV="$WORK/env.prod"
cat >"$PRODENV" <<'EOF'
INSTALLATION_DOMAIN=collectives.eyelock.net
POSTGRES_PASSWORD=s3cr3t
DATABASE_URL=postgres://collective:s3cr3t@postgres:5432/collective_prod?sslmode=require
ANTHROPIC_MODEL=claude-opus-4-8
EOF
PRODM="$WORK/env.prod.merged"
"$GEN" --channel prod --merge "$PRODENV" >"$PRODM"
check "channel-emit stamps the COLLECTIVE_CHANNEL marker" \
  "grep -qx 'COLLECTIVE_CHANNEL=prod' '$PRODM'"
check "channel-merge preserves the per-channel DATABASE_URL (still a secret, still its own DB)" \
  "grep -q '^DATABASE_URL=postgres://collective:s3cr3t@postgres:5432/collective_prod?sslmode=require' '$PRODM'"
check "channel-merge preserves the operator knob in a channel file" \
  "grep -qx 'ANTHROPIC_MODEL=claude-opus-4-8' '$PRODM'"
check "channel canonical block still owns no secrets" \
  "! sed -n '/managed by render-config.sh/,/collective canonical config <<</p' '$PRODM' | grep -qE '^(POSTGRES_PASSWORD|DATABASE_URL|COLLECTIVE_ROOT_KEY)='"
check "channel-merge is idempotent" \
  "'$GEN' --channel prod --merge '$PRODM' | diff -q - '$PRODM' >/dev/null"
check "channel block wires the shared infra-layer scanner (ADR-0145/0163 — the silently-deferred service)" \
  "grep -qx 'SECURITY_SCANNER_URL=http://security-scanner:7700' '$PRODM'"

# --- issuer scoping per channel (ADR-0163 §1, #546 virgin-box deadlock) ------
# The prod channel must trust ONLY c1+, never c0 — c0's realm belongs to edge
# and may not exist yet on a fresh box.
check "prod channel's OIDC_ISSUER_URLS carries c1 but not c0" \
  "grep -q '^OIDC_ISSUER_URLS=https://c1.collectives.eyelock.net/auth/realms/c1\$' '$PRODM'"
check "channel scoping leaves the box-wide Caddy host list untouched" \
  "grep -q 'CADDY_SITE_ADDRESS=c0.collectives.eyelock.net, c1.collectives.eyelock.net' '$PRODM'"
check "non-channel emit is unaffected by the scoping (still lists every realm)" \
  "grep -q 'OIDC_ISSUER_URLS=https://c0.collectives.eyelock.net/auth/realms/c0,https://c1.collectives.eyelock.net/auth/realms/c1' '$EMIT'"

# Emit mode carries the channel marker too.
check "channel emit (no file) stamps COLLECTIVE_CHANNEL=edge" \
  "INSTALLATION_DOMAIN=collectives.eyelock.net '$GEN' --channel edge | grep -qx 'COLLECTIVE_CHANNEL=edge'"

# A non-channel merge must NOT stamp a channel marker (backward compatible).
check "non-channel merge emits no COLLECTIVE_CHANNEL marker" \
  "! grep -q '^COLLECTIVE_CHANNEL=' '$M3'"

# ELEVATED-A, config layer: fail closed when a channel file targets the WRONG DB.
CROSSENV="$WORK/env.prod.crossed"
cat >"$CROSSENV" <<'EOF'
INSTALLATION_DOMAIN=collectives.eyelock.net
POSTGRES_PASSWORD=s3cr3t
DATABASE_URL=postgres://collective:s3cr3t@postgres:5432/collective_edge?sslmode=require
EOF
check "channel-merge FAILS CLOSED when a prod file points at the edge DB" \
  "! '$GEN' --channel prod --merge '$CROSSENV' >/dev/null 2>&1"
# Capture first (avoid pipefail masking: the command intentionally exits non-zero).
CROSSMSG="$("$GEN" --channel prod --merge "$CROSSENV" 2>&1 || true)"
check "the cross-DB failure names the isolation invariant" \
  "printf '%s' \"\$CROSSMSG\" | grep -q 'isolation'"

# The edge channel accepts the edge DB (the mirror of the above).
EDGEENV="$WORK/env.edge"
cat >"$EDGEENV" <<'EOF'
INSTALLATION_DOMAIN=collectives.eyelock.net
POSTGRES_PASSWORD=s3cr3t
DATABASE_URL=postgres://collective:s3cr3t@postgres:5432/collective_edge?sslmode=require
EOF
check "channel-merge accepts an edge file that targets the edge DB" \
  "'$GEN' --channel edge --merge '$EDGEENV' >/dev/null 2>&1"
EDGEM="$WORK/env.edge.merged"
"$GEN" --channel edge --merge "$EDGEENV" >"$EDGEM"
check "edge channel's OIDC_ISSUER_URLS carries c0 but not c1 (#546)" \
  "grep -q '^OIDC_ISSUER_URLS=https://c0.collectives.eyelock.net/auth/realms/c0\$' '$EDGEM'"

# The owner login migrate uses is held to the same rule.
OWNERENV="$WORK/env.prod.owner-crossed"
cat >"$OWNERENV" <<'EOF'
INSTALLATION_DOMAIN=collectives.eyelock.net
DATABASE_URL=postgres://a:b@postgres:5432/collective_prod
MIGRATE_DATABASE_URL=postgres://c:d@postgres:5432/collective_edge
EOF
check "channel-merge FAILS CLOSED when migrate's login points at the other DB" \
  "! '$GEN' --channel prod --merge '$OWNERENV' >/dev/null 2>&1"

# compose.channel.yml hands each service only the settings it lists, so every
# setting a service's source names must be on its list.
ROOT="$(cd "$HERE/../.." && pwd)"
# Every setting the installation can set: the env examples and the files that write them.
KNOWN="$({ grep -ohE '^#? ?[A-Z][A-Z0-9_]+=' "$HERE"/env.example "$HERE"/env.prod-channel "$ROOT"/.env.example 2>/dev/null
           grep -ohE '^[A-Z][A-Z0-9_]+=' "$HERE"/render-config.sh; } | tr -d '#= ' | sort -u)"
# settings_named DIR... — the known settings the non-test source names.
settings_named() {
  grep -rhoE '"[A-Z][A-Z0-9_]+"|env\.[A-Z][A-Z0-9_]+' "$@" --include='*.go' --include='*.ts' \
    --exclude='*_test.go' --exclude='*.test.ts' --exclude-dir=node_modules --exclude-dir=dist 2>/dev/null \
    | sed -E 's/"//g; s/^env\.//' | sort -u | grep -Fxf <(printf '%s\n' "$KNOWN") || true
}
# listed SERVICE — the keys its environment block in compose.channel.yml has, anchors expanded.
listed() {
  awk -v svc="$1" '
    /^x-env-/ { split($0, h, /[&]/); anchor=h[2]; next }
    /^services:/ { anchor=""; inservices=1; next }
    !inservices && anchor != "" && /^  [A-Z]/ { k=$1; sub(/:.*/,"",k); of[anchor]=of[anchor] " " k; next }
    inservices && /^  [a-z]/ { cur=$1; sub(/:$/,"",cur) }
    inservices && cur==svc && /<<: \[\*/ { n=split($0, a, /[*]/); for(i=2;i<=n;i++){ r=a[i]; sub(/[],].*/,"",r); m=split(of[r],ks," "); for(j=1;j<=m;j++) print ks[j] } }
    inservices && cur==svc && /^      [A-Z][A-Z0-9_]*:/ { k=$1; sub(/:.*/,"",k); print k }
  ' "$HERE/compose.channel.yml"
}
for pair in registry:services/registry gateway:services/gateway logger:services/logger \
            meter:services/meter notifier:services/notifier web:services/web \
            concierge:services/concierge/src collective-mcp:adapters/collective-mcp/src; do
  svc="${pair%%:*}"; dir="$ROOT/${pair#*:}"
  missing="$(comm -23 <(settings_named "$dir") <(listed "$svc" | sort -u) | xargs)"
  check "$svc is given every setting its source names${missing:+ (missing: $missing)}" "[ -z '$missing' ]"
done
check "no channel service is handed a whole env-file" "! grep -qE '^\s+env_file:' '$HERE/compose.channel.yml'"
for admin in POSTGRES_PASSWORD KEYCLOAK_ADMIN_PASSWORD; do
  check "no channel service is given $admin" "! grep -qE '^ +$admin:' '$HERE/compose.channel.yml'"
done

# An unknown channel name is rejected.
check "an unknown --channel value is rejected" \
  "! '$GEN' --channel staging --merge '$PRODENV' >/dev/null 2>&1"

# A first-render file with no DATABASE_URL yet (secret arrives later) is allowed.
NODBENV="$WORK/env.prod.nodb"
cat >"$NODBENV" <<'EOF'
INSTALLATION_DOMAIN=collectives.eyelock.net
POSTGRES_PASSWORD=s3cr3t
EOF
check "channel-merge allows a file whose DATABASE_URL secret is not set yet" \
  "'$GEN' --channel prod --merge '$NODBENV' >/dev/null 2>&1"

printf '\n%d passed, %d failed\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ]
