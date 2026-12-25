# ADR-0016: Separate Partner row per collective (same human, different UUIDs)

## Status

Accepted — 2026-05-22

## Context

The same human may participate in multiple collectives. Two questions arise:

1. **Is "kai-in-c0" the same identity as "kai-in-c1" for billing, audit, and access purposes?**
2. **What's the relationship between an OIDC user (the human) and a `partners` row (their identity within a collective)?**

Two design options:

- **One global Partner per human.** Single `partners` row; collective membership stored separately. Same identity flows across collectives.
- **Separate Partner per collective.** Two collectives → two `partners` rows for the same human. Identity is per-collective.

## Decision

**Separate Partner row per collective.**

- `partners` table has `UNIQUE (collective_id, username)`. The username can be the same across collectives, but the row is distinct.
- The OIDC subject (the human) maps to multiple `partners.id` UUIDs, one per collective they participate in.
- All ACLs, role assignments, interaction history, and audit trails reference the collective-specific `partners.id`.

## Consequences

**Positive:**
- Per-collective audit is self-contained. "Kai's interactions in c0" never accidentally include c1.
- Per-collective billing has a single Partner UUID to attribute against.
- Identity-context separation: a Partner who's a board member in one collective and a regular contributor in another doesn't conflate the two.
- Schema simplicity: every tenant table just keys on `partners.id` — no extra "membership" indirection.

**Negative:**
- A human moving between collectives can't take their history with them — each collective is its own identity ledger.
- Cross-collective discovery (Phase 3+) needs an explicit "this human is also active in collective X" link if we want it (we don't yet).
- OIDC-level identity (the email or sub claim) is the only place where the cross-collective link is implicit; we don't surface it.

## Alternatives considered

- **One global Partner.** Cleaner for a single human's mental model; entangles audit and billing across collectives; permissions don't naturally express "I'm board-level in c0 but a contributor in c1."
- **Hybrid: global identity + per-collective profile.** Some properties global (e.g. preferred name), some per-collective (display name, role). Adds complexity; rejected as premature.

## References

- [`tools/migrate/migrations/00001_baseline.sql`](../../../tools/migrate/migrations/00001_baseline.sql) — `UNIQUE (collective_id, username)` on partners
- ADR-0014 (Multi-collective tenant isolation)
