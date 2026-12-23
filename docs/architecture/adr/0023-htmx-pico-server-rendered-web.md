# ADR-0023: Web stack — htmx + Pico CSS + server-side Go templates

## Status

Accepted — 2026-05-22

## Context

Phase 2 introduces a web UI for non-technical Partners (the "Priya" persona). The web stack has knock-on effects: build tooling, hosting model, client/server boundary, accessibility surface, AI-agent consumability.

Options:

- **SPA framework** (React, Vue, Svelte). Standard modern choice. Requires Node build pipeline, JS bundle, separate JSON API surface, hydration story.
- **htmx + server-rendered HTML.** Pages are HTML fragments returned by the server. JavaScript is minimal (htmx itself + small islands where needed). No build step.
- **Plain server-rendered HTML, no htmx.** Form posts everywhere. Pre-2015 web.

A richer component library is not needed at the start: anything that plugs in off the shelf can be added later.

## Decision

**htmx + Pico CSS + server-side Go templates**, no build pipeline.

- A new `services/web/` Go service serves HTML via `html/template`.
- Pico CSS loaded from CDN provides sensible defaults (typography, forms, tables) without configuration.
- htmx (also from CDN) handles partial-page updates: form submits, on-change handlers, fragment swaps.
- Where rich client-side state is genuinely needed (a hypothetical drag-and-drop agent builder canvas), add a small JS island in `static/` — htmx's recommended escape hatch.
- The web service calls the registry/gateway HTTP APIs on behalf of the logged-in user (it has their session-stored JWT).

## Consequences

**Positive:**
- Same Go stack as the rest of the backend — no Node toolchain to maintain, no SPA framework drift.
- "Robot-friendly" thesis holds: htmx pages are HTTP endpoints returning HTML; AI agents and MCP clients can consume the same routes the browser does. A React SPA would split the surface in two.
- Auth integration is simpler — server-side session cookie holds the JWT; no token-in-localStorage anti-pattern.
- Style/swap-out: replacing Pico with a CDN-hosted Tailwind or design system is one `<link>` change.
- Tutorials and the CLI continue to work without web-related drift.

**Negative:**
- Rich client-side state (canvas, real-time previews) is harder than in a SPA. Mitigated by JS islands for the specific cases that need it; defer until a real need surfaces.
- CDN dependency for CSS/JS — for production, we'd self-host or pin versions. Dev is fine.
- The Phase 2 plug-in marketplace and visual agent builder (Wave 2 C2/C3) may need more JS than htmx alone provides. Each can land an island when built.

## Alternatives considered

- **React/Next.js.** Conventional; gives the team SSR + interactivity + standard tooling; introduces Node build complexity, a separate JSON API surface, and the AI-agent split.
- **Plain HTML forms (no htmx).** No JS at all; loses partial updates, the ACL editor's live preview, the live access test panel — all of which are real UX wins in C2.
- **Vue + Vite, server-rendered with VitePress.** Lighter than React; same Node-pipeline + SPA-split issues at a smaller scale.

## References

- [`services/web/`](../../../services/web/) — implementation
- ADR-0013 (Native-first clients with web parity)
- ADR-0024 (OIDC redirect with PKCE for web)
