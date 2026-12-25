# ADR-0019: ACL audit via before/after JSONB snapshots, not diffs

## Status

Accepted — 2026-05-22

## Context

Wave 1 C2 adds an audit trail for ACL changes. Each PUT on `/v1/agents/{id}/acls` produces one audit row. The schema choice for that row affects what queries are cheap and what's recoverable:

- **Diff-style**: store only the changed rows (added/removed/level-changed) as a delta.
- **Snapshot-style**: store the complete ACL set both *before* and *after*.

The ACL set per agent is small — typically a handful of rows, occasionally a few dozen, never thousands.

## Decision

**Store full before/after JSONB snapshots** in the `acl_changes` table.

```sql
CREATE TABLE acl_changes (
  id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id   UUID NOT NULL REFERENCES collectives(id),
  agent_id        UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  changed_by      UUID NOT NULL REFERENCES partners(id),
  before_snapshot JSONB NOT NULL,
  after_snapshot  JSONB NOT NULL,
  reason          TEXT,
  changed_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

The snapshot is the JSON array of `{subject, level}` pairs at that point in time. Diffs (UI's "Sam went from full → denied") are derived at render time.

The PUT handler writes the snapshot in the **same transaction** as the ACL replace + the `acl.changed` outbox event. Audit can never disagree with the data.

## Consequences

**Positive:**
- Diffs are derivable from snapshots; snapshots are *not* derivable from diffs.
- "Show me the ACL state on date X" is a direct lookup — no diff replay.
- "Restore to this point" is a single column copy from `after_snapshot`.
- Tutorial 12 demonstrates the audit row carries a meaningful before/after for non-trivial cases.

**Negative:**
- Slight storage overhead: ~100 bytes per agent typically. Acceptable for any plausible Phase 2/3 scale.
- Snapshots include rows that didn't change in this PUT; UI must compute the diff client-side or server-side to show "what changed."

## Alternatives considered

- **Diff-only.** Storage-efficient; loses the "what was the state at time X" query without diff replay; restoring requires walking the audit log from creation.
- **Snapshot + diff.** Both stored; redundant; one is always derivable.
- **Reference an immutable ACL version table.** Like Git's tree objects — content-addressed, deduped. Massively more code; not justified at this scale.

## References

- [`tools/migrate/migrations/00001_baseline.sql`](../../../tools/migrate/migrations/00001_baseline.sql) — acl_changes table
- [`services/registry/agent_acls.go`](../../../services/registry/agent_acls.go) — PUT handler writes the snapshot in-tx
- ADR-0018 (acls vs access split)
