# ADR-0003: External tools stay external

## Status

Accepted — 2026-05-19

## Context

Collective sits adjacent to several first-party tools owned by the same team or community:

- `eyelock/ynh` — the harness assembly engine (`brew install ynh`).
- `eyelock/termq` — native macOS terminal app with MCP integration.
- `eyelock/assistants` — reference Partner Workspace with cross-vendor plugin manifests.
- Larkspur — a Partner-built local agent runtime.

For each, we face a temptation to absorb the code into the monorepo to "move faster." This collides with the reality that each tool has its own users, release cadence, and surface area beyond Collective's needs.

## Decision

External tools stay external. They are **dependencies, not absorbed code**.

- Collective consumes YNH via its public CLI + plugin manifest format.
- TermQ is consumed via a separate `adapters/termq/` MCP bridge in this repo (small adapter; the app itself is external).
- `eyelock/assistants` is referenced as a marketplace; not vendored.
- Larkspur is evaluated as a Phase 2 downloadable-plugin distribution mode.

When Collective needs functionality from an external tool, the preferred order is:
1. Use the tool's public API/contract as-is.
2. If a small adapter is needed, build it under `adapters/<tool>/` in this repo.
3. If the tool needs new public surface, contribute upstream.
4. Only as a last resort, fork.

## Consequences

**Positive:**
- Boundary discipline: each tool has clear ownership and public contract.
- Reuse: when YNH gains a feature (e.g. a new plugin manifest field), Collective picks it up without merging diverged code.
- "Build on YNH for plugin distribution" (Wave 2 design) is structurally clean — no temptation to reinvent.

**Negative:**
- Coordinating breaking changes across repos requires explicit work.
- "Just one small change" pressure when a tool's public surface doesn't quite fit; resist by adapting locally.

## Alternatives considered

- **Vendor everything into the monorepo.** Faster short-term, but kills the boundary that makes each tool independently usable.
- **Fork-and-modify.** Long-term divergence; gets worse over time.

## References

- [`overview.md`](../overview.md) §"What's NOT in this repo"
