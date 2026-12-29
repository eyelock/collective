<!-- audience: operator -->
# Change management — moving a running box safely

Procedures for changing an installation that is already live without losing data
or uptime.

- [deploy-and-rollback.md](deploy-and-rollback.md) — the tag-driven release
  pipeline: build + push to GHCR, the deploy script, rc rehearsals, rollback, and
  the migration failure mode.
- [separate-channels.md](separate-channels.md) — give each channel and database
  its own roles, keys and network on a running box, and turn each back off.
- [keycloak-postgres-migration.md](keycloak-postgres-migration.md) — the one-time
  H2→Postgres cutover (ADR-0123): export → deploy → import → verify, and rollback.
- [fk-preflight.md](fk-preflight.md) — `make fk-preflight`: the read-only,
  cross-tenant FK gate to run before the ADR-0067 composite-FK migration.
- [containerized-acceptance.md](containerized-acceptance.md) — run the e2e suite
  against the prod images locally; the parity proof for Dockerfile / prod-compose changes.
- [security-advisory-merge.md](security-advisory-merge.md) — merge a security advisory fix past
  the branch rulesets, then restore and check them (`tools/advisory-merge.sh`).
- [aws-cost-reduction.md](aws-cost-reduction.md) — the Graviton (`t4g.large`) cutover sequence +
  rollback, S3 lifecycle rules, the Compute Savings Plan purchase runbook, and why a
  multi-small-instance split was rejected (0.6-closeout S8, #435).

See also: [Data & recovery](../data/README.md) before any risky migration ·
[Incident response](../incident/README.md) if a deploy goes wrong.
