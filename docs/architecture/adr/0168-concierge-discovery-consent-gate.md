# ADR-0168 — Ask before you cross: a consent gate on Concierge-discovered agents

**Status:** Proposed
**Implementation:** Design-only — sketched alongside the #467 transparency fix (attribute the agent's name in the transcript); no build agreed
**Date:** 2026-07-05
**Builds on:** ADR-0058 (persistent Concierge front door), ADR-0061 (concierge orchestration layer — the discover→probe→broker tool loop this ADR gates), ADR-0054 / FR31 (owner-side pre-run approval gate — the *shape* this reuses, decider flipped), ADR-0078 (conversation grouping key — the scope this reuses for "once per conversation"), ADR-0095 (non-unique agent names — why the disclosure has to name an owner, not just an agent)
**Relates:** ADR-0160 (the intern loop — a future `dispatch` step onto a *stranger's* agent should share this same consent surface, not invent a second one)

---

## Context

Issue #467 fixed the Concierge transcript always labelling every assistant turn "Concierge," even when the drawer was talking to a specific Partner's agent — the reply now carries that agent's name. Fixing that exposed the sharper problem it was masking: **on the front door (`/v1/chat`), the user usually has no idea an agent switch is about to happen at all.**

The flow this ADR gates, in the concierge's tool loop (`services/concierge/src/chat.ts`, `runChatLoop`):

1. The user asks an open question — no `@mention`, no explicit target.
2. The model calls the `discover` tool, gets back candidate agents (frequently owned by other Partners).
3. The model calls `probe` (a free capability check) and then `interact`. The system prompt (`CONCIERGE_SYSTEM_PROMPT`) asks the model to probe first and to confirm with the user before dispatching.
4. `interact` calls gateway `POST /v1/broker` directly (`tools_brokerage.ts`) — the real invocation happens inside the tool round-trip, before the user sees anything.
5. Only *after* the agent has run does the gateway attach the safeguards envelope (`applySafeguards`, `services/gateway/main.go` — invoked strictly after `invokeAgent` returns) and only after that does the reply (with the #467 fix, correctly attributed) reach the drawer.

So the sequence is **discover → invoke → disclose**, when the thing a person actually wants is **discover → disclose → consent → invoke**. The disclosure ("this response is from an AI agent operated by kai, not from kai directly") is honest, but it arrives after the fact — the same shape of problem FR31 (ADR-0054) solved for *owners* ("don't let an agent run and only find out afterward"), now showing up for *askers* talking to a stranger's proxy for the first time.

Two existing mechanisms are close but don't fit as-is:

- **`probe` (ADR-0061's discover→probe→broker path).** Already exists, already free (no billing), and is exactly the right *capability* check — but it's advisory-only: it doesn't pause anything.
- **FR31's `pending_interactions` gate (ADR-0054).** The closest structural precedent — a durable pre-invocation row, fail-closed, replay-on-confirm. But it's the wrong *decider*: FR31 pauses for the agent's **owner** to approve inbound work. Here the person who needs a beat to decide is the **requester** — the human who asked the open question and is about to have their words routed to someone else's agent.

There's also a precedent already in place for the exact UX shape needed: **the `@mention` retarget-only pause** in `services/web/handlers_concierge.go` (`handleConciergeAsk`, lines ~79-108). When a mention resolves but leaves no question text, the handler doesn't broker anything — it re-renders the drawer showing the new target and waits for the next submit. No turn is appended, no call is made, the state is just visibly updated. That's precisely "pause, show what's about to happen, wait for the human's next move" — this ADR generalises it to the front door, where the target is chosen by discovery instead of typed by the user.

## Decision (proposed shape)

### 1. Gate applies only to the front door, only to agents the requester doesn't own

The `@mention` / "Ask this agent" path (`services/web`) is **not gated** — naming an agent by hand *is* the consent act; a second confirmation would be friction over nothing. The gate applies only to the `/v1/chat` orchestration path, and only when the candidate agent's owner is not the requester themself. An agent talking to its own owner's other agents needs no third-party consent step.

### 2. One confirmation per (conversation, agent), not per turn

Scope the gate to the existing ADR-0078 `conversation_id` grouping key: the first time the front door wants to hand off to a given agent within a conversation, it pauses; once confirmed, every subsequent turn to that same agent in that same conversation proceeds without re-asking (matching how `@mention` retargeting already establishes a standing "asking X" context for the rest of the thread). A fresh conversation (new question, `Clear`, or retarget) resets it.

### 3. Enforcement point: the concierge's own `interact`/`ask` tool handlers, not the model

The tool loop's system prompt already *asks* the model to check with the user first; this ADR makes that structural instead of aspirational. When `interact`/`ask` (`adapters/mcp-tools/src/tools_brokerage.ts`) is about to dispatch to an agent that hasn't been confirmed for this `(conversation_id, agent_id)` pair, it does **not** call `POST /v1/broker`. Instead it returns a tool result telling the model a confirmation is required — the model can only relay that back to the human, it cannot manufacture a reply, because no invocation happened and there is nothing to relay *but* the pending confirmation.

This is a **trust/UX gate, not a security gate** — the harm being prevented is "the user's words went to a stranger's agent without them noticing," not unauthorized access. ACLs and RBAC remain the actual authorization boundary and are untouched by this ADR; the concierge service is a trusted internal caller, so it self-reporting "this needs confirmation" is an acceptable enforcement point (unlike FR31, which gates a security-relevant auto-invoke and rightly lives at the gateway).

### 4. A visible confirmation card, not a hidden one

Rendered the same family as an ordinary concierge turn (`conciergeTurn` in `services/web/session.go`), but as a distinct shape — the agent's name, its owner, and a one-line capability teaser drawn from the `discover`/`probe` result (e.g. "This looks like a job for **tell-me-a-joke**, kai's agent. Continue?") with **Confirm** / **Not now** actions. No reply turn is appended until the user acts:

- **Confirm** → `POST /concierge/confirm/{id}` replays the stored request through `interact`, which now proceeds to `/v1/broker`; the real reply lands labelled with the agent's name (#467) and its safeguards envelope, exactly as today — just no longer a surprise.
- **Not now** / ignored → nothing happens. The user can keep talking to the front-door Concierge; a *different* discovered candidate is not blocked by an earlier decline.

### 5. Storage: lightweight and ephemeral, unlike FR31's durable inbox row

FR31's `pending_interactions` is deliberately durable and inbox-visible — it survives across sessions because the *owner* may not be online when the request arrives. This gate has no such requirement: the requester is mid-conversation, synchronously, right now. A short-TTL row (e.g. 10 minutes, or conversation end) recording `(collective_id, conversation_id, requester_partner_id, agent_id, agent_name, agent_owner_username, teaser, status)` is enough — no notifier involvement, no cross-session visibility. This is *not* a reuse of `pending_interactions` (different decider, different lifecycle); it's a small new table.

## Consequences

- **Disclosure moves from after-the-fact to before-the-fact** for the one case that actually needs it — crossing from the Concierge's own mask into a specific stranger's proxy. Every other path (the Concierge answering as itself, or an explicit `@mention`) is unaffected.
- **One more round-trip on first contact with any given agent per conversation** — by design; subsequent turns in the same thread are unaffected, so a real back-and-forth with a confirmed agent stays as fast as it is today.
- **The concierge tool loop's discover→probe→broker sequence gets a real backstop.** The system prompt's "confirm with the user" guidance stops being purely aspirational — the model literally cannot dispatch around it, because the invocation only exists after confirmation.
- **A new small ephemeral table**, deliberately not layered onto `pending_interactions` — keeps FR31's owner-consent semantics and this requester-consent gate legible as two different things sharing a shape, not one overloaded mechanism.
- **This ADR's surface is a natural landing spot for ADR-0160's future `dispatch`-onto-a-stranger's-agent step**, if the intern loop ever proposes routing a Partner's own agent's work to someone else's proxy — that should reuse this consent gate rather than invent a second one (see Open questions).

## Open questions

1. **Should collective-owned "public" agents (demo fixtures, onboarding guides — ADR-0134) be exempted?** They have no individual owner to be surprised about, but a blanket "no owner → no gate" rule needs a real definition of "collective-owned" that survives `owner_scope` edge cases.
2. **What happens to a pending confirmation across a page reload / new device?** Given the short TTL and synchronous framing, probably "it's just gone" (re-ask on next attempt) — but this needs to be an explicit choice, not an accident of session storage.
3. **Does `probe`'s existing free capability check fold into the confirmation card's teaser, or does confirming re-run it?** Reusing the already-fetched `discover`/`probe` result avoids a second no-op call but means the teaser could be stale if the user takes the full TTL to decide.
4. **Interaction with ADR-0160's dial.** If the intern loop ever lets a Partner's *own* agent hand work to a *different* Partner's agent autonomously, does that "dispatch to a stranger" path reuse this exact gate, or does the ADR-0160 autonomy dial subsume it at the Orchestrator notch? Flagging now so the two ADRs don't grow two competing consent surfaces.
5. **Decline UX** — does a "Not now" leave any trace in the transcript (so a Partner reviewing history later can see a hand-off was offered and refused), or does it vanish entirely? Leaning toward a faint dismissed-state trace for the same reason ADR-0058's disclosures exist: the point is transparency, and a silently-vanishing offer undercuts that.
