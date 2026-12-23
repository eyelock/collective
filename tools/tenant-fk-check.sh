#!/usr/bin/env bash
# tenant-fk-check — fail if any FK between two tenant-scoped tables is
# single-column (#931). ADR-0067 requires the composite
#   FOREIGN KEY (collective_id, col) REFERENCES parent (collective_id, id)
# so the database itself refuses a cross-tenant reference. New tables kept
# reintroducing single-column FKs (#931, and the routing columns fixed in
# 20261029224823); this sweeps the live schema after migrations, so the next
# one fails CI instead of shipping.
#
# Exempt parents: collectives (the tenant root itself) and roles (system roles
# have NULL collective_id and are shared cross-tenant, ADR-0015).
#
# Runs psql inside the compose Postgres by default (as the e2e suite does);
# override with PSQL, e.g. PSQL="psql postgres://user:pw@host:port/db".
set -euo pipefail
PSQL=${PSQL:-docker compose exec -T postgres psql -U collective -d collective}

# shellcheck disable=SC2086  # PSQL is a command line, split on purpose
violations=$($PSQL -tA -c "
SELECT c.conrelid::regclass || '.' || a.attname || ' -> ' || c.confrelid::regclass
       || '  (' || c.conname || ')'
FROM pg_constraint c
JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = c.conkey[1]
WHERE c.contype = 'f'
  AND array_length(c.conkey, 1) = 1
  AND c.confrelid::regclass::text NOT IN ('collectives', 'roles')
  AND EXISTS (SELECT 1 FROM information_schema.columns
              WHERE table_schema = 'public' AND table_name = c.conrelid::regclass::text
                AND column_name = 'collective_id')
  AND EXISTS (SELECT 1 FROM information_schema.columns
              WHERE table_schema = 'public' AND table_name = c.confrelid::regclass::text
                AND column_name = 'collective_id')
ORDER BY 1;")

if [ -n "$violations" ]; then
  echo "✗ single-column FKs between tenant-scoped tables (ADR-0067 wants (collective_id, col)):"
  while IFS= read -r v; do echo "    $v"; done <<<"$violations"
  echo "  Fix with a corrective migration; see 20261030113302_tenant_composite_fks_remaining.sql."
  exit 1
fi
echo "✓ every FK between tenant-scoped tables is composite (ADR-0067)"
