# ADR-0013: Native-first clients with web parity

## Status

Accepted — 2026-05-19

## Context

The PRD positions Collective as a Partner-facing platform. Partners interact with it from clients — terminal, web, eventually mobile. The conventional ordering for a new platform is "web first, native later" because web has the lowest distribution friction.

Collective's deciders observed:

- The founding Partners are technical and prefer terminal-first tooling.
- TermQ (a native macOS terminal) already exists and pairs naturally with MCP.
- Phase 2's non-technical Partners (Priya, Marcus) need web — but Phase 1 doesn't.
- Native UX gives a better experience where it counts (latency, integration with system shortcuts) for the kind of "always-running assistant" the platform aspires to.

## Decision

**Native-first clients with web parity.**

- **Phase 1**: CLI + TermQ as the primary clients. No web UI.
- **Phase 2**: web UI lands (htmx + Pico, see ADR-0022) **with parity** to the CLI — every backend endpoint reachable via both. Native macOS continues via TermQ; iOS deferred.
- **Phase 3**: iOS. Android in later phases. The web UI remains as the lowest-friction surface for non-technical Partners.

"Web parity" is a constraint: every endpoint the CLI uses must be reachable from the web UI, and the other way round. No CLI-only or web-only features.

## Consequences

**Positive:**
- Phase 1 doesn't get bogged down in web design while the platform is still being shaped.
- TermQ users have a first-class experience from day one.
- Web in Phase 2 ships against a stable backend, not a moving target.
- The CLI is the canonical surface — when web UX needs revision, the API doesn't.

**Negative:**
- Non-technical Partners can't use the platform until Phase 2 web ships.
- Maintaining client parity is real work (every new feature lands in CLI + web).
- The discoverability story for a new Partner without TermQ in Phase 1 is poor.

## Alternatives considered

- **Web-first.** Conventional; loses Phase 1's tight terminal-first iteration; non-trivial UI work before product-market fit.
- **CLI only, no other clients in Phase 1.** Simpler; misses the TermQ opportunity for an early native UX win.
- **Mobile-first.** Wildly premature.

## References

- [`overview.md`](../overview.md) §"Cross-cutting Decisions"
- [`adapters/termq/`](../../../adapters/termq/)
- ADR-0022 (Web stack: htmx + Pico + server-side Go templates)
- PRD §"Phase 2 — Partner Ready"
