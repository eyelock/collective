# ADR-0127 — Agents are addressed by owner-qualified name; names resolve to ids server-side

**Status:** Accepted
**Date:** 2026-06-23
**References:** ADR-0095 (template agents made names non-unique), ADR-0061 (Concierge chat loop), ADR-0058 (persistent Concierge drawer), ADR-0099 (associate visibility), ADR-0094 (collective-owned agents), issue #239 (Concierge anti-confabulation grounding), NFR10 (never surface ACL details)

---

## Context

Running another Partner's agent by name failed. When asked to "ask @quillfox to tell-me-a-joke", the Concierge could see QuillFox's agents (they list in Directory and it can enumerate them) but would not **execute** one — it flip-flopped between fabricating plausible-looking agent UUIDs and refusing with *"I don't have a verified agent ID … I can't use one I haven't actually retrieved from the tools,"* and ended up **asking the human to paste in a UUID**. That last part violates the platform's standing "no UUIDs in the UI" rule outright.

Three things combined to cause it:

1. **No owner-scoped discovery.** "@quillfox" is an *owner*, but the only search tool (`discover`) matched the keyword against agent **name + description only**. `discover q="quillfox"` returned nothing, so the model concluded QuillFox had no agents. `list_members` returns members but not the agents they own. There was **no path** from a named Partner to the agents they own.

2. **ADR-0095 made agent names non-unique.** Template copies mean `tell-me-a-joke` exists once per Partner (dana, priya, quillfox …). Resolving "@quillfox's tell-me-a-joke" to a single id is a **database join on (owner, name)** — but the system left that join to the LLM, asking it to filter same-named candidates in its head.

3. **The #239 anti-confabulation grounding overcorrected.** The grounding added to stop the model inventing agents ("never claim you looked it up", "you can't use an id you didn't retrieve") was so strict that, once unsure *which* same-named id was really QuillFox's, the model refused to use ids it had legitimately retrieved — false refusals where #239 had wanted honest "no match".

The deterministic broker path (a resolved `agent_id` → `/v1/broker` → gateway, ADR-0058) already existed and worked. The only way to reach it was a **leading** `@agent` that resolved **by bare name, first-match** — unreachable for a mid-sentence mention and incapable of owner disambiguation.

## Decision

**An agent is addressed by an owner-qualified name, and resolving a name to an `agent_id` is the system's job — never the Partner's, and never solely the LLM's judgement.**

1. **Registry — owner-scoped lookup (the primitive).** `GET /v1/agents` gains `?owner=<username>` (case-insensitive), composable with `?q=`. It is a pure `AND` narrowing on top of the ADR-0099 visibility filter — it can only shrink the visible set, never widen it, and never bypasses the share-subject gate. A non-empty `owner` excludes collective-owned agents (which have no owner).

2. **Concierge — `discover` exposes `owner`.** The tool (and `/v1/discover`) forward `owner` to the registry. The tool description tells the model: to find a named Partner's agents, pass `owner=<username>`; names are not unique, so `owner` is how you tell same-named agents apart.

3. **Concierge system prompt — use what you retrieved.** Added guidance, alongside (not replacing) the #239 grounding: the `agent_id` in a discover/get_agent result **is** tool-retrieved data — use it directly to interact/ask; **never ask the Partner for an id or UUID**; disambiguate same-named agents by `owner_username`; to *run* an agent use `interact` (assistant), reserving `ask` for a question a human answers later; and act on ids but do not print them — refer to agents and people by name.

4. **Web drawer — owner-aware deterministic targeting.** `resolveAtMention` understands `@agent`, `@owner @agent`, and `@agent @owner`, resolving owner-qualified mentions to a *specific* agent against the caller's visibility-scoped agent list and routing to the reliable `/v1/broker` path. A bare name that collides across owners is **not** silently first-matched; the drawer asks which one, **by owner name** (`Try "@quillfox @tell-me-a-joke"`) — never a UUID. An owner-only or unknown leading mention falls through to the `/v1/chat` front door.

**Access is unchanged and remains the sole authority on invocation.** All of the above changes only *how an `agent_id` is found*. Every interaction is still ACL-checked at the gateway (`ResolveAccess`, ADR-0015/0099) before any invocation, regardless of how the id was obtained. Discovery visibility ≠ access: an owner-restricted agent (e.g. `tell-me-a-secret`) may be discoverable yet still deny on `interact`. A denial reads to the Partner as *"I couldn't find a match for that"* (NFR10) — never as "exists but blocked".

## Consequences

- "Ask @quillfox to tell-me-a-joke" works: discovery is owner-aware, the same-named collision resolves by owner deterministically, and the Partner is never shown or asked for a UUID.
- The LLM no longer performs an in-its-head DB join; the #239 grounding stays strict without producing false refusals.
- New surface area is small and additive (`?owner=` is a no-op when empty), so existing callers are unaffected.
- The web resolver reads the caller's existing `/v1/agents` list and filters owner client-side — no extra registry round-trip, same visibility scoping.

## Alternatives considered

- **Better prompting only.** Rejected as the primary fix: leaning *harder* on the LLM to juggle ids is exactly what #239 warned against. Prompt guidance is layer 3 of a deterministic-first design, not the whole of it.
- **A dedicated `list_partner_agents` tool.** Rejected in favour of an `owner` param on the tool the model already knows (`discover`), keeping the catalogue small.
- **Surface a typeahead-picked, id-bearing token from the UI.** Heavier UI change; deferred. Owner-qualified `@owner @agent` mentions reach the same deterministic target with the typeahead the drawer already has.
