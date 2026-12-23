# ADR-0160 — The intern loop: reactive drafting agents + a proactive Concierge

**Status:** Proposed
**Implementation:** Design-only; the Open questions below remain unresolved and no build is agreed
**Date:** 2026-07-04
**Inspired by:** an external write-up of an AI intern that lives in a team chat. This ADR imports its mechanisms while keeping Collective's decomposition.
**Builds on:** ADR-0072 (unified tasks & tickets — the passive task record this makes reactive), ADR-0058 (the Concierge front door this turns from pull to push), ADR-0141 (outbox-signalled SSE — the live spine reactive *event* notices ride), ADR-0122 (notification one-model — routing), ADR-0054 / FR31 (owner approval gate — the pre-run consent boundary this ADR *relocates*, not subsumes — see §4), ADR-0135 (external-identity "post/show as the person" — the release step), ADR-0117/0118/0119 (llm.usage ledger + true-cost + caller-pays key resolution — who pays for autonomous work)
**Depends on (not optional flavour):** the **parked schedule spine** — the Signal tier's most valuable behaviours (staleness, follow-up, "you haven't released this draft") are *timers, not events*, and the SSE spine (ADR-0141) carries only things that happen, not time passing. Either Signal ships event-only in v1 or this ADR un-parks part of the schedule spine (see §5).
**Relates:** ADR-0133 + ADR-0158 (Skills IDE + capture-from-use — how a seeded generic agent specialises into a Partner's proxy over time), ADR-0134 (collectives own workspaces — the workspace/key machinery a seed reuses, but a per-user seed is `owner_scope=partner`, **not** collective-homed — see §1), the engagement-level spectrum (collective-concepts)

---

## Context

A user may expect that logging a task **against themselves** will cause an agent to go and do the research. It does not, because in Collective today a task is a **passive record** (ADR-0072). Nothing watches the task stream and dispatches work.

That expectation is the important signal. When a person assigns work and assumes it just *happens*, the intern metaphor is already doing the teaching and the product hasn't caught up. The intern design — an AI "intern" resident in a team chat — is the same metaphor made real: *receive work, have it reviewed, be steered.* The convergence with Collective's founding model (agents as proxies for expertise; the question → review → engagement spectrum as the steering loop) is close enough that the intern design's mechanisms are worth importing directly.

The key observation: **The intern design is one blob that Collective already splits into two roles.**

- The intern design is simultaneously the *hands* (does the research, drafts the reply) **and** the *attention* (notices, nudges, follows up).
- Collective already has both halves as distinct primitives: **the Partner's agent** (proxy for their expertise — the hands) and **the Concierge** (ADR-0058 — the interface/assistant — the eyes and voice).

Keeping them separate is an advantage, not a compromise: "who does the work" and "who keeps you on top of it" are different jobs, and conflating them is why single-blob interns become noisy and unaccountable.

This ADR captures the model that fell out of that investigation. It is deliberately a **draft** — the transport, metering, and identity primitives all already exist; what is unsettled is where the default trust/spend notch sits (see Open questions).

## Decision (proposed shape)

### 1. Every user gets a seeded default agent

The reactive loop needs something to dispatch to. Today agents are created only by explicit act (the `setup-agents` flow), so a brand-new Partner has no agent and the loop has no hands. **Seed a generic, general-purpose worker agent per user at onboarding** — `owner_scope=partner`, in the *Partner's own* workspace (it reuses the workspace/key machinery of ADR-0134, but it is **not** homed in `__collective__`; that path is for collective-owned fixtures, and a personal intern is neither collective-owned nor collective-visible).

The seed starts deliberately generic — a blank intern. Over time it **specialises into the Partner's proxy** as capture-from-use (ADR-0133 §S5 / ADR-0158) folds their corrections and workflows into its skills. The compounding arc is the point: *the intern that learns your job.* At creation time the Partner may always pick a more specific agent instead; the seed is the fallback, not the only option.

**This is a new agent-creation path, and the house lifecycle rule demands a full sibling-invariant sweep** — this section is the draft's weakest and each of these is a real design decision, not a detail:

- **ACLs.** A seed with no ACLs is fail-closed and therefore useless for drafting on inbound items until configured. Does it default to a self-only "draft for my own inbox" grant (the minimum the loop needs) and nothing outbound? Fail-closed is the invariant; "useful on day one" must be reconciled against it, not assumed.
- **Caller-pays key resolution.** A blank onboarding seed drafting under caller-pays (ADR-0119) resolves *whose* key before the Partner has configured anything? Almost certainly the collective-tier default — but that means the collective silently eats every new Partner's seed spend until they set their own, which must be a conscious choice, not a fallback nobody decided.
- **Directory / audit clutter.** N thousand never-used seed agents must not pollute discovery directories or audit surfaces. A seed likely stays hidden until first used (lazy-visible), or is created lazily on first dispatch rather than at onboarding.
- **Promotion / nomination.** A personal seed is not nominable to collective scope (ADR-0109) until deliberately promoted; the seeding path must not accidentally create a promotion surface.

### 2. A drafting layer under the whole engagement spectrum

The reactive capability is **not** "agents on tasks." It generalises to every inbound work item — a self-logged task, a task/review/question arriving **from another Partner or Associate** — as a single shape:

> **synchronous assignment → asynchronous drafting → human-gated release**

- **Synchronous assignment.** At the moment work lands, the user is asked *what to set loose on it* — pick an agent by name (typeahead, never a UUID — house rule) or accept the seeded default. This is a blocking, cheap decision point.
- **Asynchronous drafting.** The chosen agent goes off and does the work (research, or a proposed response) on the existing outbox/SSE spine (ADR-0141). It drafts; it does not act on the counterparty.
- **Human-gated release.** The draft comes back to *the user*, not to the counterparty. The user reviews and releases — and release, when the item is inbound from another party, is the "post/show as the person" step (ADR-0135). This is the intern design's "have work reviewed and be steered," pointed at the Collective inbox instead of a Slack thread.

The event source is an **internal domain event** (task/review/question created), which is *simpler* than the intern design's version: we own the event and already have the spine to carry it, so no webhook-normalisation layer is needed.

### 3. The Concierge becomes proactive — a chief-of-staff, not just an answerer

Today the Concierge is **pull**: the Partner asks, it answers (ADR-0058). This ADR makes it **push**. The Concierge subscribes to the Partner's event stream and:

- **notices** things happening for them (task arrived, review came in, an agent finished a draft, a response is going stale);
- **proposes** what should happen next — including *offering the dispatch* from §2 ("this review just came in from an Associate — want your research agent to draft a reply?"), so the synchronous-assignment moment lives inside a Concierge nudge rather than bolted onto a form;
- **follows up** — closes the loop it opened, making sure agent output actually reaches the Partner and becomes actionable instead of dying in an unread notification. The Concierge is the accountability layer.

This is the follow-on the SSE/streaming spine was always meant to unlock (ADR-0141).

### 4. One per-user dial governs how far the Concierge travels alone

The loop is always the same five steps:

> **notice → propose → dispatch → draft → release**

The per-user setting is simply **how far along that chain the Concierge is allowed to travel before it must hand back to the Partner.** This is a single **three-notch** dial, not a pile of toggles:

| Notch | Concierge stops after | Behaviour | Spend |
| --- | --- | --- | --- |
| Signal | **notice** | Prioritised "waiting on you" digest | ~free (rules over events) |
| Advisory | **propose** | Suggests next actions / dispatches | modest (judgment = LLM) |
| Orchestrator | **dispatch → draft** | Sets the Partner's agent loose on their standing say-so; **release always hands back** | real (worker execution) |

**The dial stops at three.** A fourth "Auto" notch — *post as the Partner, unreviewed* — is deliberately **not** on this axis. Open question 2 shows why: the trust grant to auto-post is almost certainly *per-relationship* or *per-engagement-level* (auto-respond to a trusted colleague but never a stranger; auto-post a question but always review consultancy work) — that is a **matrix**, not the next notch on a linear dial. Auto-post lives in the Open questions, not the table.

This one knob does replace what would otherwise be two scattered settings (the advisory-vs-orchestrator choice and a global auto-dispatch toggle). But it **does not cleanly subsume the FR31 approval gate — it *relocates the consent boundary*, and the ADR must own that shift:**

- **FR31 (ADR-0054) is pre-run consent:** the owner approves *before the agent runs*, so a declined or unwanted job costs nothing.
- **The Orchestrator notch is post-draft consent:** the agent has already run and the tokens are already burned when the Partner reviews. For a bad or unwanted draft that is the difference between "declined, cost nothing" and "reviewed, cost real money."

That is a genuine **pre-spend → post-spend** move in the consent boundary. It may well be the right trade — *drafts are the product*, and a Partner who set the dial to Orchestrator has given standing consent to that spend — but §5's honesty pitch only holds if this is stated, not papered over as "the gate is just a notch." Each notch up is an escalating trade of **spend committed before review**, which is exactly what the Partner must be able to reason about when they set it.

### 5. Spend tiers make "proactive" affordable and honest

A proactive Concierge spends money **unprompted** — today all Concierge spend is user-initiated, so "who pulled the trigger" gets blurry. The dial resolves it because spend is not uniform across the loop:

- **Signal tier — ~free, but split by what drives it.** Noticing is deterministic rules, no LLM. But the rules come in two kinds and only one is free *today*:
  - **Event-driven notices** (a task arrived, an agent finished a draft) ride the existing outbox/SSE spine (ADR-0141) and ship in v1.
  - **Timer-driven notices** (this is *going stale*; this has been *waiting on you too long*; you *still* haven't released that draft) are about time *passing*, which the event spine cannot observe. These are the most valuable Signal behaviours and they **require a clock** — i.e. un-parking part of the schedule spine. **This ADR must pick one:** ship Signal event-only in v1 (arrival/completion notices, no staleness) and defer timers to a follow-on slice, or un-park the schedule spine as a hard dependency of v1. The draft's default recommendation is *event-only v1, staleness as the first schedule-spine slice.*

  Either way the tier costs no LLM, so it runs **always-on for everyone** — the free-`discover`-tier analog, and the answer to the unprompted-spend worry: paying attention is free.
- **Judgment tier — modest spend.** The moment proposals are actually *smart* (this review deserves a drafted reply while that one is an FYI; summarising agent output so the Partner can act) it is LLM reasoning and real tokens. You can get good *signals* free; you cannot get good *proposals* free.
- **Worker tier — real spend.** Dispatch sets an agent loose doing research/drafting — the actual money. Caller-pays (ADR-0119) still holds; the dial is what records the Partner's standing consent to that spend.

### 6. Explicitly not in this draft

- **No implicit "every self-logged task spawns an agent."** The intern design forbids credentials in reactive/scheduled tasks precisely to stop unattended actions causing harm; silent auto-dispatch of every task is the same failure mode. Dispatch is an explicit assignment (§2), surfaced loudly (§3) — honouring the Partner's intent without making every task a silent billable run.
- **No serverless plumbing.** The intern design's soft-timeouts / checkpoint-at-tool-boundary / bundling pain come from Vercel serverless. Collective runs its own gateway and already avoids most of it — that complexity is a cautionary tale, not a model to copy.
- **No new transport.** Reactive events ride the existing outbox → SSE spine (ADR-0141); routing rides the notification one-model (ADR-0122).

## Consequences

- **The task record stops being inert.** ADR-0072 tasks (and reviews/questions) gain a reactive dimension: an assignable agent and a drafted-response lifecycle. This is the largest surface — it touches every inbound item, not just tasks.
- **The Concierge grows a standing per-user attention model** — a durable view of the Partner's open loops (what is pending, waiting on them, gone stale). Its session-log-in-Redis is the analog; the "state of the Partner's world" is new state to hold.
- **A single, legible three-notch trust dial** replaces the advisory/orchestrator choice and a global auto-dispatch toggle — but it *relocates* the FR31 consent boundary from pre-run to post-draft rather than composing cleanly with it (§4). Auto-post stays off the dial as a separate per-relationship/per-engagement grant (OQ2).
- **Metering stays honest at the notice layer** — the free Signal tier lets attention be always-on with zero spend. It is honest at the spend layer *only if* the pre-spend→post-spend shift (§4) is surfaced to the Partner when they set the dial: at Orchestrator, "who pulled the trigger" is the Partner's *standing* say-so, and the tokens burn before they review the draft. That must be visible in the setting, or the honesty claim is hollow.
- **Onboarding gains a dependency:** every user must be seeded with a default agent, or the loop has no hands.

## Open questions (the reason this is a draft)

1. **Where does the default notch sit?** Advisory is the safe default (proposes, cheap, no trust cost); Signal is even safer but less useful; Orchestrator must be *earned*, never a peer default. The starting notch is the one genuinely unsettled product decision.
2. **Auto-post (the "off-dial" fourth capability): what is the grain of the trust grant?** A property of the *agent* (I trust this well-drilled agent everywhere), the *relationship* (auto-respond to a trusted colleague, never a stranger), or the *engagement level* (auto-post questions, always review consultancy work)? This is almost certainly a **matrix**, which is exactly why it is not a notch on the linear dial (§4). Where it is stored, and whether it exists at all in v1, is open.
3. **Is the pre-spend → post-spend consent shift (§4) acceptable, and how is it made visible?** At Orchestrator the tokens burn before the Partner reviews. Is standing consent on the dial enough, or does a spend ceiling / per-item confirm-the-first-N-times ramp need to sit under it before silent dispatch is earned?
4. **Signal tier scope in v1** — event-only (ships now on ADR-0141) or does staleness/follow-up un-park the schedule spine as a v1 dependency (§5)? Draft leans event-only, staleness as the first schedule-spine slice.
5. **Seed agent invariants (§1)** — the ACL default (self-only draft grant?), the caller-pays key a blank seed resolves to before configuration, and lazy-vs-eager creation to avoid directory/audit clutter. Each is unresolved.
6. **Seed agent skills** — does the generic seed ship with any baseline skills, or is it genuinely blank and grown only by capture-from-use (ADR-0158)?

## Relationship to the smart-routing draft (eval-proven model routing)

A parallel investigation draft — **ADR-0159, *"eval-proven smart model routing"*** — also lands a Concierge-suggests capability. Both drafts were authored claiming `0159`; ADR-0159 merged to `develop` first and keeps the number, so **this ADR is `0160`** (the next free number).

The two are **complementary, not competing**, and they must **share one proactive-Concierge surface** rather than stand up two:

- **This ADR owns the surface.** The `notice → propose` channel (§3–§4) is the general proactive-Concierge mechanism: the Concierge notices something about the Partner's world and proposes an action, gated by the per-user dial.
- **Smart-routing is a *producer of one proposal type* onto that surface.** *"Skill X passes its own evals on a cheaper model — enable routing to save \$Z/mo, here's the evidence"* is exactly a §3 **propose**. It is not a second suggestion channel; it is one more thing the proactive Concierge surfaces, subject to the same per-user dial. Smart-routing's own "suggest, never silently switch" boundary is simply that *its capability never travels past `propose`* on this dial — it stops before `dispatch`, always handing the routing flip to the Partner.
- **The two "dials" are different axes — do not conflate them.** This ADR's dial is **per-user autonomy** (how far the Concierge travels before handing back). Smart-routing's dial is **per-skill routing fidelity** (Static / Pre-classify / Cascade). They share only the medallion-derived *metaphor*; they are orthogonal settings, and neither subsumes the other.
- **The free-vs-paid tiers already align.** Detecting a routing *candidate* is meter arithmetic (`volume × price_gap`) — a Signal-tier freebie (§5). Producing the *recommendation with evidence* requires the eval sweep — real spend — which maps to this ADR's judgment tier and to smart-routing's §5 cost-bearer policy.

**Sequencing.** This ADR is nearer-term (its transport/identity/notification primitives all exist; its gaps are policy decisions). Smart-routing is blocked on its request→skill attribution question. So this ADR should land the proactive-Concierge surface first; smart-routing plugs its routing recommendation into that surface when its attribution question resolves — it must **not** stand up a parallel suggestion path in the meantime.
