# ADR-0011: Go for backend, TypeScript for the concierge

## Status

Accepted — 2026-05-19

## Context

Collective's backend services have two distinct workload profiles:

- **The latency-sensitive gateway, registry, projection workers, and meter**. Hot-path code with strict <200ms p95 budget (NFR1). Long-running daemons with minimal LLM interaction.
- **The concierge**. LLM-driven capability discovery and brokerage; benefits from rapid SDK iteration (Anthropic SDK, MCP SDK, prompt-tuning).

These two profiles point to different language ecosystems.

## Decision

- **Go** for the latency-sensitive backend: gateway, registry, logger, meter, notifier, web, adapters/termq.
- **TypeScript** (Node, pnpm) for the concierge.

The choice is not a "language religion" — it's pragmatic per-service. The same approach applies to future services: pick the language that fits the workload.

## Consequences

**Positive:**
- Go gives us fast startup, predictable GC, easy single-binary deploys, mature HTTP/database libraries.
- TypeScript gives the concierge first-class access to the Anthropic SDK, MCP TS SDK, and faster iteration on prompt code.
- The split mirrors the platform's architecture — boundary between "platform that brokers" (Go) and "LLM-aware mediator" (TS).

**Negative:**
- Two language toolchains to maintain (`go.mod`, `package.json`).
- Cross-language refactors (e.g. the C3 `subject_id` rename) require touching both stacks.
- Sharing code between services is harder; we duplicate small things like JWT claim parsing.

## Alternatives considered

- **All Go (concierge ported to Go).** Loses the Anthropic SDK ergonomics; doable but slower to iterate on LLM logic.
- **All TypeScript.** Loses Go's latency advantages for the gateway; possible but not justified.
- **Rust for the gateway.** Even faster; smaller talent pool; complexity not justified at Phase 1 scale.

## References

- [`services/gateway/`](../../../services/gateway/) (Go), [`services/concierge/`](../../../services/concierge/) (TS)
- ADR-0002 (Polyglot monorepo)
- PRD NFR1
