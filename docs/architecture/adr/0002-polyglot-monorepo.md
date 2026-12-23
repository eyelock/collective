# ADR-0002: Polyglot monorepo with logical separation

## Status

Accepted — 2026-05-19

## Context

The Collective platform involves at least three distinct technology stacks:

- **Go** for the latency-sensitive gateway and the bulk of the backend services (registry, logger, meter, notifier).
- **TypeScript / Node** for the concierge — its LLM-driven discovery role benefits from the SDK ecosystem and rapid iteration there.
- **SQL** for the durable substrate (Postgres).

We need to choose how source code is organised — a single repo with all services, or a repo-per-service.

## Decision

Use a **polyglot monorepo with logical separation**.

- One Git repo (`collective`) holds every first-party service.
- Each service has its own `go.mod` or `package.json`, declaring its own dependencies.
- A root `go.work` ties Go modules together for local cross-service edits without `replace` directives.
- A root `pnpm-workspace.yaml` does the same for the TypeScript surface.
- Service directories under `services/<name>/`, clients under `clients/<name>/`, adapters under `adapters/<name>/`, shared infra under `infra/`, docs under `docs/`.
- Each service builds and tests independently; the repo-level `make` targets compose them but don't require them to share build steps.

## Consequences

**Positive:**
- Cross-service refactors (e.g. changing the `collective_id` schema in Wave 0) land in one PR with full test coverage across consumers.
- Onboarding contributors see the whole platform in one clone.
- Tooling (linters, CI, codegen) configured once at the repo root.

**Negative:**
- CI runs are larger by default; per-service caching matters.
- "Repository owns the boundary" discipline must be enforced manually — nothing stops a service from importing a peer's internal package. We rely on convention plus code review.
- Releases must be tagged per-service if services version independently.

## Alternatives considered

- **Polyrepo (one repo per service).** Stronger boundary enforcement, but cross-cutting changes become multi-PR coordination; harder to keep schema in sync.
- **Single-language monorepo (e.g. all Go).** Would simplify tooling but forces the concierge into Go, losing the LLM-SDK ergonomics.
- **Submodules.** Adds operational friction (submodule init/update churn) without clear gain.

## References

- [`overview.md`](../overview.md) — components and tech-per-service
- [`go.work`](../../../go.work), [`pnpm-workspace.yaml`](../../../pnpm-workspace.yaml)
