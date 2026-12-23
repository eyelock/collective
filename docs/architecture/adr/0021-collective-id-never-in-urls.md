# ADR-0021: `collective_id` never appears in URLs

## Status

Accepted — 2026-05-22

## Context

Wave 0 added `collective_id` to every tenant-scoped table and to every JWT (ADR-0014). The question for the URL design: should the collective slug appear in URL paths?

Options:
- **In the path**: `/v1/c/{collective}/workspaces/{slug}/...` — explicit, future-proofs for multi-tenant routing.
- **Hostname**: `community.collectives.org/workspaces/{slug}/...` — each collective is a different deployment.
- **JWT-implicit only**: `/v1/workspaces/{slug}/...` — collective comes from the bearer token.

In Phase 2 there's one collective (`c0`). Phase 3 envisions multiple, but the deployment model (one DB per collective? one shared DB with tenant scoping?) isn't decided yet.

## Decision

**`collective_id` never appears in URL paths.**

- URLs stay collective-agnostic: `/v1/workspaces/kai`, `/v1/agents/{id}/access`, etc.
- The JWT carries `collective_id` (slug). Services extract it via middleware (ADR-0014).
- Internal services (registry, meter, notifier) accept `?collective_id=<slug>` as a query param — gateway/concierge pass it from JWT-extracted state. This is plumbing, not user-visible URLs.
- **Phase 3 multi-collective identifies the collective via deployment hostname**. `community.collectives.org/workspaces/kai` reads as "the workspace called kai in the community collective." The JWT's `collective_id` is validated against the hostname-derived expectation.

## Consequences

**Positive:**
- URLs are shorter and cleaner. Day-to-day "I want to share a link" is friction-free.
- The user-facing slug namespace (`kai`, `community`, `support`) is unconstrained by URL-encoding concerns for collective slugs.
- Phase 3 multi-collective doesn't require URL changes — just hostname routing.
- Mirrors GitHub's "yourorg.github.com" model.

**Negative:**
- Looking at a URL alone, you can't tell which collective it belongs to. You have to know the hostname or check the JWT.
- Cross-collective tooling (Phase 3+) that aggregates across collectives needs hostname-aware deep links.
- If a Partner shares a URL out of context (no hostname visible), the recipient doesn't immediately know which collective.

## Alternatives considered

- **`collective_id` in path** (`/v1/c/{slug}/...`). Explicit; ports cleanly to multi-tenant Phase 3 without hostname routing; verbose for single-collective Phase 2.
- **Hostname-only routing from day one.** Requires DNS + cert work in Phase 2 dev that we don't need yet.
- **Subdomain in path** (`/v1/{collective}/...`). Worst of both worlds — URL clutter and no real benefit.

## References

- ADR-0014 (Multi-collective tenant isolation)
