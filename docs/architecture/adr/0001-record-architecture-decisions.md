# ADR-0001: Record architecture decisions

## Status

Accepted — 2026-05-19

## Context

Collective is being built across multiple services and languages. As decisions accumulate, the rationale behind them tends to be lost — to memory drift, to team changes, to chat scrollback that nobody re-reads. New contributors (human or AI) join with no traceable record of *why* the system is shaped the way it is.

We want a lightweight, durable record of decisions that:

- Captures the reasoning, not just the outcome
- Lives alongside code, versioned and reviewable
- Can be referenced from PRs, code comments, and future ADRs
- Is short enough to actually be written

## Decision

We will use **Architecture Decision Records** (ADRs), one markdown file per decision, stored under `docs/architecture/adr/`, numbered sequentially.

Each ADR follows a fixed structure: Status, Context, Decision, Consequences, Alternatives considered, References.

ADRs are immutable once accepted. To change a decision, write a new ADR that supersedes the old one. The old one stays in place with its `Status` updated to `Superseded`.

## Consequences

**Positive:**
- Decisions become discoverable and citable.
- Reviewers can see the *why* in code review without asking.
- Future-self has the original reasoning to push against, not vague memory.

**Negative:**
- Small process overhead per decision.
- Risk of writing too many trivial ADRs (mitigated by the "non-trivial only" guideline in [`README.md`](./README.md)).

## Alternatives considered

- **Inline code comments** — too local; doesn't capture cross-cutting decisions.
- **PR descriptions** — get lost; not discoverable from code.
- **Wiki / Confluence** — drifts from code; permissions overhead; bad for AI agents joining the repo.

## References

- [Michael Nygard, "Documenting Architecture Decisions"](https://cognitect.com/blog/2011/11/15/documenting-architecture-decisions)
- [`README.md`](./README.md) — process and conventions
