# ADR-0132 — A shared `collective-foundations` plugin: the platform's model, codified once as a skill

**Status:** Accepted
**Implementation:** Implemented (branch `feat/foundations-plugin`)
**Date:** 2026-06-25
**Builds on:** ADR-0062 (plugins / skills / YNH), ADR-0025 (build on YNH for distribution), ADR-0117 (metering), ADR-0043 (governance / no self-grant)
**Relates:** ENH #317 (dev-facing harness audit + `skills-check`), ENH #318 (partner-facing harness audit + evals)

---

## Context

The platform's *why* — what a Collective is, why access is fail-closed, why an agent is a proxy and not an endpoint, what the engagement spectrum is for, why skills (not bloated system prompts) are the unit of reuse — lives only in `docs/concepts/` as human prose. Nothing loads it into an agent's or a developer's working context.

The cost is concrete and recurring: an agent (human or LLM) that needs the model must re-derive it from the docs every time, or proceed without it. Designing a Partner's first agents means re-reading the conceptual model from scratch, and capturing it in one session's private memory fixes understanding for *one* agent, once. That is a systemic knowledge gap being paid for as a personal one, repeatedly, by everyone.

Two structural facts made it worse:

- **The two harness trees are siloed.** Developer tooling lives in `.claude/` (autoloads when the repo opens); Partner tooling is the `collective-partner` plugin published via `.claude-plugin/marketplace.json`. A developer opening the repo never loads the Partner skills, so they never meet the platform *as a user* — the audience that most needs the shared model is the one without it.
- **The platform's own runtime agents** (the Agent Builder, the Concierge, a Partner's personal agents) need the same model, and had no shared artifact to compose.

Three consumers, one body of knowledge, zero shared source. The fix should embody the platform's own thesis: codify expertise **once**, as a reusable, attributable, portable **skill** — not re-derive it privately. (Rejected the obvious shortcut of folding the model into the existing `collective-partner` plugin: "concepts" is neither partner- nor dev-specific, and coupling it to the partner bundle is the taxonomy smell that breeds drift. Also rejected inlining the model into each agent's system prompt — that is the precise anti-pattern this platform exists to abolish.)

## Decision

Introduce a **neutral, shared plugin `collective-foundations`** in the existing `eyelock-collective` marketplace, holding one canonical skill, **`collective-concepts`** — the loadable distillation of `docs/concepts/` + the governing ADRs (the concept docs remain the human source of truth; the skill cites them).

**One skill, three consumers:**

1. **Developers** — `.claude/settings.json` registers the marketplace (`extraKnownMarketplaces`) and enables the plugin (`enabledPlugins`), so opening the repo offers `collective-foundations` (and `collective-partner`, so developers also learn the platform as users).
2. **Partners** — they install `collective-foundations` from the marketplace like any plugin.
3. **Runtime agents** — the same `SKILL.md` body uploads as a platform skill (agentskills.io format is byte-compatible) and is attached as the `collective-orientation` skill on platform agents (the Agent Builder, a Partner's welcome agent).

**Layout** (multi-plugin-in-one-repo, per the Claude Code marketplace spec):

```
.claude-plugin/marketplace.json          # eyelock-collective — now lists two plugins
.claude-plugin/plugin.json               # collective-partner (source ".", unchanged)
skills/ agents/                          # collective-partner's artifacts (unchanged)
plugins/collective-foundations/
  .claude-plugin/plugin.json             # skills-only plugin
  skills/collective-concepts/SKILL.md
  skills/collective-concepts/evals/evals.json
```

The marketplace registration uses a **github source** (`eyelock/collective`), not a relative `directory` path: a relative marketplace source resolves to the main checkout and is **not worktree-safe**. It activates for developers once this lands on the default branch.

`tools/skills-check.sh` gains the foundations tree (and its manifest check is generalised to resolve plugin paths relative to each plugin's source root, so subdirectory-sourced plugins validate correctly); `tools/skills-eval/run.sh` gains the foundations skills root. The new skill ships its `evals/evals.json`, matching the #317/#318 convention.

## Consequences

**Positive**
- The model is codified once, in step with `docs/concepts/`, and `skills-check` fails loud if a cited path rots.
- Developers load the shared concepts (and Partner skills) locally — they finally meet the platform as users.
- The runtime `collective-orientation` skill and the harness skill are the *same artifact* — the harness now practises what the platform preaches.

**Costs / follow-ups (deliberately not in this slice, to keep it focused and reviewable)**
- **De-dup:** `partner-essentials`, `collective-explorer`, and `collective-docs` still restate slices of the model; a follow-up should trim them to reference `collective-concepts` instead.
- **Symmetry:** `collective-partner` stays root-sourced while `collective-foundations` is subdirectory-sourced; relocating the partner plugin under `plugins/` for symmetry is optional and deferred (it moves the recently-merged #318 artifacts).
- **Platform upload:** attaching the skill as `collective-orientation` on a collective's runtime agents is an operator step, not a code change here.
- `enabledPlugins` force-enables the plugins at project scope (developers are prompted at first trust, then cannot disable them locally) — intended, but worth noting.
