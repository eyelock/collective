# ADR-0138 — Runtime skill injection: Sovereign (on-platform) and Native (vendor) modes, per skill, with an RBAC collective cap

**Status:** Accepted
**Implementation:** S2a (Sovereign path) BUILT on `feat/skills-ide-s2-runtime-skills`. Migration `20260626211843_skill_runtime_mode_native_cap` adds `skills.runtime_mode` + the `skill:set-native` slug. Gateway run-prep (`services/gateway/skill_injection.go`) loads enabled skills, resolves effective mode live (fail-closed), decrypts Sovereign bodies, and composes a delimited skills section passed via `LLMRequest.SkillsContext` — separate from the persona, as an Anthropic `cache_control` system block / leading OpenAI system message. The collective cap is a collective-scoped `workspace.owner` role override (`CollectiveAllowsNative`/`SetCollectiveNativeAllowed`), read live each run via `GET /v1/collectives/skills-native-allowed` and managed by the `collective:admin` Sovereign-only switch. Per-skill control + Partner default + the (disabled) Native toggle ship in the web editor/settings/admin console. NATIVE injection (vendor upload) is **deferred** to a later slice. **One resolved ambiguity vs the ADR text:** the cap is read at collective grain (does the collective grant `skill:set-native` to its owning role) rather than per-individual-owner — operationally equivalent, simpler, and avoids reassigning owners off the shared system role.
**Date:** 2026-06-26
**Builds on:** ADR-0062 (plugin/skills model, per-workspace AES-256-GCM encryption — this finally implements its *runtime* injection), ADR-0119 (multi-vendor BYOK — the vendor-neutral requirement), ADR-0117/0118 (true-cost metering — the cost transparency), ADR-0061 (concierge orchestration — the run path), ADR-0015 (RBAC checks permission slugs, never policy in code — the collective cap), ADR-0089 (guards resolve live via `s.perms`, never stored/local state — the live mode resolution), ADR-0080 (partner preferences — the per-Partner default), ADR-0133 (the Skills IDE — this is the S2 runtime foundation)
**Relates:** #343 (S2 Bronze smoke run rides this), agentskills.io spec + Anthropic `container.skills` / OpenAI Responses-API `shell`+`environment.skills` native Skills APIs

---

## Context

ADR-0062 says a platform agent loads its skills as **injected context** when it runs. That is **not implemented**: `ListEnabledSkillsForAgent()` exists but is only called by the git/bundle endpoint (to ship skills for *download* to a client harness) — it is **never injected into an actual agent run**. So today a Partner's skill only helps once it is pulled down to their own Claude Code; it does *nothing* when their agent runs on Collective. The platform's core promise — *"your expertise makes your agent better, here"* — is unwired server-side. S2 (Bronze smoke run, #343) forces this gap closed, because it must run an agent *with a skill loaded*.

Meanwhile both vendors now ship first-class, agentskills.io-format-native runtime skills: **Anthropic** (`container: {skills:[{skill_id}]}` + the `code_execution` tool, beta) and **OpenAI** (Responses API `shell` tool + `environment.skills:[{skill_reference}]`). Both upload-and-reference-by-id, both do progressive disclosure, both run bundled scripts in a sandbox. That is a real option — but it stores a **persistent copy of the Partner's skill on the vendor's servers** (not zero-data-retention on Anthropic) and couples to the agent's vendor. The platform's spine — multi-vendor BYOK (0119), EU-sovereignty (0075/0083), skills as Partner IP encrypted on-platform (0062) — means a single forced choice (all-vendor or all-roll-our-own) is wrong.

## Decision

Implement runtime skill injection as **two user-chosen modes, per skill**, with control split across three tiers and the effective mode **resolved live**.

**The two modes.**
- 🛡️ **Sovereign** *(default)* — the platform composes the skill's **full body** into the run's context itself, each run (softened by prompt caching). The skill is **never handed to the vendor as a stored object**; its content is sent only as *ephemeral per-request context*. Vendor-neutral (one code path, Anthropic + OpenAI); the skill's *home* stays on-platform, encrypted per-workspace (0062). Cost: full body in context each run (metered, see below); no sandboxed scripts.
- ⚡ **Native** — the platform uploads the skill **once** to the agent's LLM vendor and references it by `skill_id` (Anthropic `container.skills` / OpenAI `environment.skills` + the code-execution/shell tool). The vendor does progressive disclosure and runs bundled scripts in its sandbox. Cost: cheaper per run; a **persistent off-platform copy** lives on the vendor (not ZDR on Anthropic); couples to the agent's vendor (re-upload on vendor switch). Native is the eventual home for ADR-0133's **deferred script execution**.

**Disclosure follows the mode, deliberately.** Sovereign = full-body-always (simple, reliable — the guidance is *always* present, no "forgot to load it"). Native = progressive disclosure (vendor-native) — which is *precisely why it costs less*. Progressive disclosure is **not** built into Sovereign; choosing Native is how a Partner gets it. This keeps the two modes conceptually distinct and the cost trade-off legible.

**Control — three tiers.**
- **Per skill** — a `runtime_mode` column on the skill (`sovereign` | `native`). The skill is the asset, so the choice rides *with* it.
- **Partner default** — an ADR-0080 preference (`skills.default_runtime_mode`, default `sovereign`); a new skill inherits it.
- **Collective cap — RBAC, not bespoke policy** — a permission slug **`skill:set-native`**. A *Sovereign-only* collective is simply one whose Partner role does not grant it; the admin-facing "Sovereign-only" switch just manages that grant (gated by `collective:admin`). No policy table, no `if collective == X` — consistent with ADR-0015.

**Effective-mode resolution — live, fail-closed (the load-bearing correctness rule).** The skill stores the Partner's **chosen** mode (intent), **never a pre-resolved value** — a stored resolution would go stale the moment a collective flips its policy. The **effective** mode is resolved **at run-prep**: `chosen`, *capped* by whether the skill's **owner currently holds `skill:set-native`** → **fail-closed to Sovereign** if not. A collective flipping Sovereign-only therefore takes effect on the *very next run*, with no stale state and **no sweep** — the permission is the live switch. This mirrors how the platform resolves all access (live, via the decision endpoint `s.perms`, never policy baked into stored state — ADR-0015/0037/0089). The write-time gate (greying out the Native toggle) is **optional UX**, not the enforcement point.

**Cost transparency.** The per-run token cost of Sovereign injection is captured automatically by the true-cost metering (0117/0118); surface the per-skill delta — *"Sovereign ≈ +N tokens/run ≈ \$X · Native cheaper"* — so the sovereignty↔cost trade is priced and visible at the point of choice.

**Where it threads the run path.** At run-prep the gateway resolves the agent + owner (`ResolveAccess`), loads the agent's enabled skills (`ListEnabledSkillsForAgent`), decrypts them (workspace key), and resolves each skill's effective mode (live, per above). **Sovereign** skills are composed into a **delimited skills section of the system context** passed to concierge — *separate from the agent's persona system_prompt* (honouring 0062's "injected context, not baked into the persona"), vendor-neutral. **Native** skills are ensured-uploaded to the agent's vendor and passed as a `skill_id` reference with the vendor's code-execution/shell tool. Concierge composes both into the provider call; metering is unchanged.

## Consequences

**Positive**
- Platform agents finally **use** their skills at runtime — closes the ADR-0062 gap; the "your expertise improves your agent *here*" value becomes real server-side.
- **Sovereignty becomes a first-class, transparent, priced, user-chosen** option — a genuine differentiator; a collective can guarantee Sovereign-only with **one RBAC switch** (a compliance lever).
- The collective cap **reuses the existing RBAC decision path** (one slug, one migration) — no parallel policy engine; the **live resolution** avoids stale state and sweeps entirely.
- Native **banks the answer to ADR-0133's deferred script execution** (vendor sandboxes) without us building one — opt-in, per skill.
- Bronze (S2b) rides directly on the Sovereign injection.

**Costs / staged**
- **Build order:** Sovereign first (the default, vendor-neutral injection — the foundational gap-closer and exactly what Bronze needs); **Native is a follow-on** — a heavier, *evolving beta* per-vendor integration (`container.skills` / shell-tool, Files API, upload + version sync) and is **gated behind the security shield (S6)** for script-bearing skills. The `runtime_mode` column + `skill:set-native` slug ship with Sovereign; the Native toggle stays disabled until the Native path lands.
- Sovereign adds per-run input tokens (metered/visible) — acceptable for the "few enabled skills" reality and softened by prompt caching; if agents accumulate many/large skills, Native (or, later, Sovereign-side progressive disclosure) is the pressure valve.
- Native's **off-platform persistent copy + not-ZDR** is a real data-residency trade — surfaced explicitly at the per-skill choice; the collective cap exists precisely to forbid it where required.
- New runtime work in the gateway→concierge path (load / decrypt / resolve / compose); the **Native vendor adapters are the largest, most volatile piece** and track the vendors' beta APIs.
