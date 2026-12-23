#!/usr/bin/env bash
# Development and e2e seed: make kai (collective c0) a platform model admin
# (ADR-0150). No migration grants the role; this runs the same operator command
# a real install uses. Idempotent. Needs a migrated database.
set -euo pipefail
cd "$(dirname "$0")/../provision-partner"
go run . platform-admin --collective-slug c0 --username kai \
	--database-url "${DATABASE_URL:-postgres://collective:dev@localhost:5432/collective?sslmode=disable}"
