#!/usr/bin/env bash
# Provision c1 into the running dev stack. Idempotent.
#
# Usage: seed-c1.sh <ngrok-domain>
#   e.g. seed-c1.sh your-domain.ngrok-free.app
#
# What it does:
#   1. Inserts the c1 collectives row (hostname = ngrok domain) via provision-collective.
#   2. Provisions the founding partner "dana" (password: dev) in the c1 realm
#      via provision-partner direct.
#
# Both steps are idempotent — safe to re-run against a live stack.
set -euo pipefail

HOSTNAME="${1:-}"
if [ -z "$HOSTNAME" ]; then
	echo "usage: seed-c1.sh <ngrok-domain>" >&2
	exit 1
fi

KC_ADMIN_PASS="${KEYCLOAK_ADMIN_PASSWORD:-admin}"
DB_URL="${DATABASE_URL:-postgres://collective:dev@localhost:5432/collective?sslmode=disable}"

echo "── seed-c1: provisioning collective row (slug=c1, hostname=$HOSTNAME)..."
cd "$(git rev-parse --show-toplevel)"
go run ./tools/provision-partner provision-collective \
	--slug c1 \
	--name "Collective One" \
	--hostname "$HOSTNAME" \
	--database-url "$DB_URL"

echo ""
echo "── seed-c1: provisioning founding partner 'dana' in realm c1..."
go run ./tools/provision-partner direct \
	--realm c1 \
	--username dana \
	--display "Dana" \
	--collective-slug c1 \
	--keycloak-admin-password "$KC_ADMIN_PASS" \
	--database-url "$DB_URL"

echo ""
echo "✓ c1 is ready."
echo "  Browse: https://$HOSTNAME  (login: dana / dev)"
echo "  Start:  COLLECTIVE_TUNNEL=$HOSTNAME make dev-c1"
