#!/usr/bin/env bash
# promote-cutover-domain.sh — swap a cutover box from drill config to real
# prod config (ADR-0163 D2, between "3. Validate" and "4. Flip" in
# docs/runbooks/change/cutover-to-three-layer.md).
#
# WHY THIS EXISTS: the cutover stands the new box up via
# two-channel-drill.sh --keep (CADDY_REAL_DNS=1 DRILL_DOMAIN=...) — reusing
# the drill's proven restore/transform/bring-up logic instead of duplicating
# it. That's correct for validating the box, but two things the drill wrote
# for ITS OWN purpose are now wrong for a box about to serve real traffic:
#   - Caddy's config only has c1.$DRILL_DOMAIN/c0.$DRILL_DOMAIN site blocks
#     (drill.yml's CADDY_REAL_DNS branch overwrote the committed Caddyfile)
#   - prod.env/edge.env carry INSTALLATION_DOMAIN=$DRILL_DOMAIN, so
#     render-config.sh derived OIDC_ISSUER_URL against the drill hostname —
#     the browser OAuth code flow (Keycloak's authorization redirect) breaks
#     even though direct token-endpoint calls keep working (they don't
#     depend on the app's own issuer config, only Keycloak's live Host
#     header) — this is what makes the gap easy to miss until a real login
#     is tried through the UI, not just curl.
# First hit live during the 2026-07 cutover: both real-domain hostnames
# served real TLS after the DNS flip, but the browser login redirected to
# the drill hostname. Codified here instead of leaving it as a manual fix.
#
#   promote-cutover-domain.sh <box-ip> <real-domain> <prod-tag> <edge-tag>
#
# Idempotent: safe to re-run (Caddyfile copy + sed are both no-ops if already
# correct; deploy.sh redeploying the same tag is a normal no-op rollout).
set -euo pipefail

HOST="${1:?usage: promote-cutover-domain.sh <box-ip> <real-domain> <prod-tag> <edge-tag>}"
DOMAIN="${2:?real domain required, e.g. collectives.eyelock.net}"
PROD_TAG="${3:?prod channel tag required, e.g. v0.5.25}"
EDGE_TAG="${4:?edge channel tag required, e.g. v0.6.0-rc.1}"
HERE="$(cd "$(dirname "$0")" && pwd)"
DUSER="${DEPLOY_USER:-deploy}"
SSH_KEY="${SSH_KEY:-$HOME/.ssh/collective_deploy}"

log()  { printf '  %s\n' "$*"; }
step() { printf '\n==> %s\n' "$*"; }
die()  { printf '\nABORTED: %s\n' "$*" >&2; exit 1; }

sshb() { ssh -i "$SSH_KEY" -o StrictHostKeyChecking=accept-new -o ConnectTimeout=10 "$DUSER@$HOST" "$@"; }
scpb() { scp -i "$SSH_KEY" -o StrictHostKeyChecking=accept-new -o ConnectTimeout=10 "$@"; }

step "Restore the committed (real-hostname) Caddyfile"
scpb "$HERE/caddy/Caddyfile" "$DUSER@$HOST:/tmp/Caddyfile.real" || die "scp Caddyfile failed"
sshb "sudo cp /tmp/Caddyfile.real /opt/collective/caddy/Caddyfile" || die "install Caddyfile failed"
sshb "sudo docker compose -f /opt/collective/compose.infra.yml -f /opt/collective/compose.infra.box.yml -p collective-infra --env-file /etc/collective/infra.env restart caddy" || die "caddy restart failed"
log "waiting for caddy to settle..."
sleep 8
sshb "sudo docker ps --filter name=caddy --format '{{.Names}} {{.Status}}'" | grep -qv Restarting || die "caddy is crash-looping — check: sudo docker compose ... logs caddy"
log "caddy up on the real Caddyfile"

step "Correct INSTALLATION_DOMAIN ($DOMAIN) in prod.env / edge.env"
sshb "sudo sed -i 's/^INSTALLATION_DOMAIN=.*/INSTALLATION_DOMAIN=$DOMAIN/' /etc/collective/prod.env /etc/collective/edge.env" || die "sed failed"
sshb "sudo grep -H INSTALLATION_DOMAIN /etc/collective/prod.env /etc/collective/edge.env" | grep -q "=$DOMAIN" || die "INSTALLATION_DOMAIN did not update in one or both files"

step "Redeploy both channels (re-derives OIDC_ISSUER_URL from the real domain)"
sshb "cd /opt/collective && sudo ./deploy.sh --channel prod $PROD_TAG" || die "prod redeploy failed"
sshb "cd /opt/collective && sudo ./deploy.sh --channel edge $EDGE_TAG" || die "edge redeploy failed"

step "Done"
log "verify: https://c1.$DOMAIN and https://c0.$DOMAIN log in through the real hostname, not $DOMAIN's drill counterpart"
