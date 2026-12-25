#!/usr/bin/env bash
# Provision c1 into the running dev stack. Idempotent.
#
# Usage: seed-c1.sh <ngrok-domain>
#   e.g. seed-c1.sh your-domain.ngrok-free.app
#
# What it does, via provision-partner converge:
#   1. Inserts the c1 collectives row (hostname = ngrok domain).
#   2. Hardens the c1 realm (realm-init).
#   3. Provisions the founding partner "dana" as c1's first admin.
#
# Sign in at https://<ngrok-domain> as dana with password "dev". The first
# sign-in asks for a new password; "dev" then stops working.
#
# Idempotent — safe to re-run against a live stack; an existing dana keeps the
# password they set.
set -euo pipefail

HOSTNAME="${1:-}"
if [ -z "$HOSTNAME" ]; then
	echo "usage: seed-c1.sh <ngrok-domain>" >&2
	exit 1
fi

KC_BASE="${KEYCLOAK_BASE:-http://localhost:8080}"
# The compose database, with no DATABASE_URL override: the member check below
# reads that one, so converge must write to it.
DB_URL="postgres://collective:dev@localhost:5432/collective?sslmode=disable"

cd "$(git rev-parse --show-toplevel)"
KEYCLOAK_ADMIN_PASSWORD="${KEYCLOAK_ADMIN_PASSWORD:-admin}" OWNER_C1_PASSWORD=dev \
	go run ./tools/provision-partner converge \
	--manifest - \
	--keycloak-base "$KC_BASE" \
	--database-url "$DB_URL" <<EOF
{"collectives": [{"slug": "c1", "name": "Collective One", "hostname": "$HOSTNAME",
  "owner": {"username": "dana", "email": "dana@example.com", "display_name": "Dana"}}]}
EOF

# converge skips an owner whose Keycloak user already exists, even with no
# member behind it (a stack whose c1 realm was imported with a "dana" user).
member=$(docker compose exec -T postgres psql -U collective -d collective -tAc \
	"SELECT 1 FROM partners p JOIN collectives c ON c.id = p.collective_id WHERE c.slug = 'c1' AND p.username = 'dana'")
if [ "$member" != "1" ]; then
	echo "seed-c1: a Keycloak user 'dana' exists in realm c1 but c1 has no member for it." >&2
	echo "  Delete that user in the Keycloak admin console ($KC_BASE, realm c1), then re-run." >&2
	exit 1
fi

echo ""
echo "✓ c1 is ready."
echo "  Browse: https://$HOSTNAME  (login: dana / dev, then set a new password)"
echo "  Start:  COLLECTIVE_TUNNEL=$HOSTNAME make dev-c1"
