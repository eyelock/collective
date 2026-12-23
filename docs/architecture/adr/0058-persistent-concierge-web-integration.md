# ADR-0058: Persistent Concierge web integration

**Status:** Accepted
**Implementation:** Implemented — Phase 4 Track B Step 1 (base template).
**Date:** 2026-05-26
**Supersedes:** —
**Superseded by:** —

## Context

The Concierge is the platform's front door: not a single agent, but an orchestration layer that progressively discovers what the collective can do, while the user simply talks to the Concierge. FR18–25 spell out the full surface: discover → probe → triage (cannot support / assistant handles / consultant needed) → broker, with honest "no match" reporting and silent denial (NFR10).

Despite all of this, the Concierge has **never been reachable from the web**. The only Concierge-shaped surface in the web service is the Wave-3 onboarding page's "Ask the guide", which posts to the gateway's `/v1/interact` against a hardcoded onboarding-guide agent UUID — not even the broker. A new Partner logging into the web has no front door.

This ADR covers the **base-template integration** (Phase 4 Track B Step 1): making the Concierge a persistent, conversational element on every web page. It is deliberately the first of the Track B steps because everything else in the redesign inherits the shell it establishes (nav structure, the drawer, the button/typography system).

### The orchestration gap

The concierge **service** already exposes `GET /v1/discover` (registry text search), `POST /v1/probe`, and `POST /v1/broker`. What it does **not** have is a conversational LLM layer that takes free text, decides whether to discover / probe / triage, and narrates the brokerage ("searching capabilities… probing agent… connecting"). The service's own code notes this: "LLM-driven discovery + probes land later."

So there is a genuine gap between the casual phrasing in the Phase-4 plan ("persistent Concierge wired to `/v1/broker`") and the orchestration vision in the founding docs. The broker requires an explicit `agent_id` — it is the **last** step of the orchestration (the connect), not the front door itself.

## Decision

### 1. A dedicated Concierge agent is the user-facing mask

We seed a fourth founding agent — `10000000-0000-0000-0000-000000000004` `concierge`, ACL `open=full`, response field `reply` — with a front-door system prompt: conversational, honest about its limits, points Partners onward to Discover / people / capabilities. The persistent web element brokers to **this agent**.

This is the faithful realisation of "from the user's perspective, they talk to the Concierge": the agent **is the conversational mask**. The discover → probe → triage orchestration the founding docs describe lands **behind the mask** in later Track B / Track D steps (see Consequences → progressive target). Shipping the mask first lets the front door exist now without blocking on the full orchestrator.

The existing `onboarding-guide` (`…0003`) is **left untouched**. Its system prompt is purpose-built to track onboarding progress and step out of the way once a Partner is fully onboarded — the opposite of a permanent front door. It continues to back the dashboard's onboarding card (Track B Step 2). Reusing it as the always-on Concierge was considered and rejected: an established Partner asking "how does billing work?" should not be congratulated on completing onboarding.

### 2. The persistent element is a collapsible right-hand drawer

A drawer docked to the right edge, present on every authenticated page, collapsed to a tab by default and expandable to a running thread. This satisfies "never requires navigation to use" while keeping a real conversation visible — richer than a one-shot header popover.

### 3. Conversation state lives in the server-side session, multi-turn

The thread is held on the existing in-memory `session` (a new `Concierge []conciergeTurn` field plus an open/closed flag), guarded by the server mutex. Because the thread hangs off `basePage.Me` (the `*session`), the drawer template reads `.Me.Concierge` directly on every page — no need to thread it through every page struct. The thread therefore **survives navigation**: a Partner can ask, move pages, and the exchange is still there.

### 4. Memory is folded into the prompt in the web layer

The gateway's dispatch is strictly one-shot — `Complete(systemPrompt, userMessage)` sends a single user turn with no history array. To give the Concierge conversational memory **without a gateway change**, the web handler composes the prior turns plus the new question into a single `query` string and sends that as the broker payload. The backend stays stateless; the multi-turn experience is assembled at the edge that owns the session.

### 5. Brokerage path

The web service gains a `concierge` service caller (`CONCIERGE_URL`, default `http://localhost:7200`) and posts to `POST /v1/broker` with `{ agent_id: <concierge>, engagement_level: "assistant", payload: { query } }`. The broker forwards to the gateway's `/v1/interact` and passes the response (`{result:{reply:…}}`) back verbatim — the same response shape the web already parses for the onboarding guide. htmx swaps the thread fragment into the drawer; the input never triggers a full page load.

### 6. Navigation restructure (base template)

The 15-item, six-section feature-index sidebar is replaced with three buckets plus secondary groups:

- **Your expertise** — Overview, Agents, Agent activity
- **The collective** — Discover (new), Forums, Projects, Network, Engagements, Invitations
- **Your engagement queue** — Inbox, Reviews, Consultancy, Notifications
- **Insights** (collapsed) — Analytics, Billing, Cost distribution, Recognition, Capability gaps, Suggestions
- **User menu** (topbar) — My profile, Workspace settings, Log out
- **Collective admin** (gated) — Admin, Nominations

The GET STARTED / Welcome nav item is removed; onboarding moves into the dashboard (Track B Step 2). `Discover` is introduced as a placeholder route this step and filled in Track B Step 3. Later Track B steps relocate the network family (Step 6) and profile (Step 7); the Insights grouping is a holding pen, not a final destination.

### 7. Button & typography system

A `.col-btn` family (`-primary`, `-secondary`, `-ghost`, `-sm`, `-block`) sized to content by default — overriding Pico's full-width-button default that made every action look equally important. Full width becomes opt-in (`.col-btn-block`) for genuine primary form submits. A small type scale as CSS custom properties replaces the ad-hoc `font-size` values scattered across the stylesheet.

This step lays down the **system** and applies it to the shared base-template chrome (the Concierge drawer, the "Ask the Concierge" control, the user menu). It does **not** retrofit the ~30 existing page templates, which keep Pico's default buttons until each page is migrated as part of its own Track B redesign step (2–9). So "no more full-width buttons for every action" lands **progressively**, page by page — a wholesale retrofit here would be a large cross-cutting diff with real regression risk on pages slated for redesign anyway.

### 8. Canned front-door reply for keyless dev

The gateway's `invokeAgentCanned` (its no-LLM-key fallback) gains a `concierge` case alongside the existing `tell-me-a-joke` / `tell-me-a-secret`. Without it, a keyless dev/demo — the current default, no `ANTHROPIC_API_KEY` set — would return `unknown agent: concierge` for the front door. The canned reply is honest that it's a standing (not tailored) response and points to Discover. The web's reply parser also ignores meta fields (`error`/`model`/`tokens`) so a failed invocation never leaks into the drawer as a "reply".

## Consequences

- **The front door finally exists on the web.** A Partner can ask the collective something from any page without touching the CLI.
- **The mask is explicitly a staging post, not the destination.** The progressive target — recorded here as binding — is an orchestration surface (a conversational concierge-service endpoint that runs discover → triage → broker and reports gaps honestly, delivering FR18–22 properly). When that lands, the web element repoints from `/v1/broker {concierge-agent}` to that endpoint; the drawer UX is unaffected. This is deliberately deferred out of the base-template PR because it is materially larger and touches the concierge service.
- **Gateway dispatch contract is untouched.** Multi-turn memory is handled at the web edge (§4). The only gateway change is the additive canned `concierge` reply (§8) — no change to the dispatch/LLM path.
- **Session memory is per-process and in-memory** (as today, per the existing `session` store note "Phase 3 swaps for a shared store"). A web restart clears open Concierge threads. Acceptable for the current single-instance deployment; the shared-store migration carries it later.
