# ADR-0025: Build on YNH for plugin distribution; don't reinvent

## Status

Accepted — 2026-05-22. Superseded **in part** by [ADR-0191](./0191-publishing-lists-an-agent-its-prompt-stays-with-its-editors.md) — the bundle gives the prompt only to members who can edit the agent and no longer carries the ACL contract; building on YNH stands.

The manifest named `.ynh-plugin/plugin.json` below is now written as `.agents/harness/plugin.json`,
by `collective publish` and by the bundle download.

## Context

Phase 2 Wave 2's "Downloadable plugins" capability lets a Partner package an agent so it can run somewhere other than the Collective's own infrastructure — on a different Partner's compute, with the original publisher's ACL contract preserved.

Initial framing implied building this from scratch: a packaging format, a runtime to execute the plugins, a marketplace / registry for discovery. That's a lot of new surface.

C3 / Wave 2 planning noted that YNH and `eyelock/assistants` already cover this. `eyelock/ynh` is already a shipped harness — a runtime that hosts AI agents and provides skills, hooks, MCP integration, cross-vendor (Claude Code / Cursor / Codex) support. Its plugin format is `.ynh-plugin/plugin.json`. `eyelock/assistants` is already a marketplace using exactly that format — a "triple marketplace" indexing plugins for Claude Code, Cursor, and YNH from one repo.

## Decision

**Build on YNH.** Don't invent a Collective-specific plugin format, runtime, or marketplace.

The architectural layering becomes:

```
┌──────────────────────────────────────────────────────────┐
│  COLLECTIVE  (cooperative platform — this repo)          │
│  Partners, ACLs, interactions, brokerage, billing        │
└──────────────────────────────────────────────────────────┘
                          │ exports agents as ↓
┌──────────────────────────────────────────────────────────┐
│  YNH  (harness layer — eyelock/ynh, shipped)             │
│  Runs agents locally; .ynh-plugin/plugin.json manifest   │
└──────────────────────────────────────────────────────────┘
                          │ published in ↓
┌──────────────────────────────────────────────────────────┐
│  MARKETPLACE  (e.g. eyelock/assistants, exists)          │
│  marketplace.json index; reference plugins; discovery    │
└──────────────────────────────────────────────────────────┘
```

The Phase 2 "Downloadable plugins" capability shrinks to:

1. **Export bridge**: `collective publish <agent_id>` writes a `.ynh-plugin/plugin.json` bundle from a Collective agent (system_prompt, response_field, ACL contract → YNH plugin metadata).
2. **ACL bridge**: the original Partner's ACL contract travels with the bundle as YNH plugin metadata. When Partner B installs and runs it via `ynh install`, the bundle still knows who can call it and under what terms.
3. **Marketplace endpoint**: the Collective itself exposes a `marketplace.json` endpoint. Any YNH user can `ynh tap <collective-url>/<partner>` and discover that Partner's published agents.

The "plugin registry" idea from earlier framing **dissolves** — there's no separate registry service because marketplaces (the YNH-existing concept) already cover discovery.

## Consequences

**Positive:**
- Massive scope reduction for Wave 2 — export + ACL bridge + endpoint, not a full new stack.
- Plugin compatibility risk (PRD risk table) drops near zero — we use the format that's already shipping.
- The Collective becomes a *cooperative layer* (who can call what, on what terms, with what billing) on top of YNH's *execution layer*. Cleanly factored.
- "External tools stay external" (ADR-0003) holds — YNH stays its own repo, Collective consumes it.

**Negative:**
- The Collective's plugin export depends on YNH's plugin schema. Breaking changes there would propagate.
- "Just one Collective-specific extension to the manifest" pressure when YNH's format doesn't quite fit. Resist; contribute upstream if needed.
- Multi-vendor marketplace (Claude Code / Cursor / YNH simultaneously) requires per-vendor manifests; YNH-only is a Phase 2 simplification.

## Alternatives considered

- **Build our own packaging format + runtime + marketplace.** A whole new platform; massive scope creep; reinvents what YNH already provides; loses the eyelock/assistants reference.
- **Use a different plugin ecosystem (e.g. VS Code extensions).** Wrong audience; not AI-agent-native.
- **Ship Phase 2 without plugin distribution.** Cuts a capability we said we'd ship; misses the "expertise-as-portable-agent" thesis.

## References

- [`https://github.com/eyelock/ynh`](https://github.com/eyelock/ynh)
- [`https://github.com/eyelock/assistants`](https://github.com/eyelock/assistants)
- ADR-0003 (External tools stay external)
- ADR-0004 (Partner Workspace as core domain concept)
