<!-- audience: operator -->
# Data & recovery

How the installation's durable state is protected and proven recoverable.

- [backups.md](backups.md) — pgBackRest → S3 (ADR-0108): how backups are
  configured, confirmed, and proven restorable (the automated B6 restore
  drill); the guardrail that never archives WAL without a reachable repo.
- [restore-drill.md](restore-drill.md) — the demonstrated DR restore drill
  (ADR-0108, #312): restore a real backup onto a throwaway box, bring the
  stack up, and prove Keycloak logins (ADR-0123) and row counts survive —
  with a receipt template for an auditable gate.

See also: [Incident: disk full](../incident/disk-full.md) — the recovery path when
WAL hoarding fills a box, which is the failure mode backups close out.
