# Tutorial 42 — Runtime Skill Injection (Sovereign)

**E2E:** `tests/e2e/60-runtime-skill-injection.sh`  
**ADR:** [0137](../architecture/adr/0138-runtime-skill-injection-sovereign-and-native.md), builds on [0062](../architecture/adr/0062-collective-plugin-model-skills-and-ynh-integration.md)  
**PRD:** FR65, NFR6

---

## What this covers

[Tutorial 41](./ynh-skills.md) introduced skills as **encrypted, downloadable**
bodies — a skill helped your agent only once it was pulled into your own Claude
Code. This tutorial closes that gap: a platform agent now **uses its enabled
skills when it runs *here*** (ADR-0138, Sovereign path).

When an agent runs, the gateway:

1. loads the agent's **enabled** skills (`agent_skills.enabled = true`) from its own
   workspace, leaving out any that are still being scanned or were rejected,
2. resolves each skill's **effective runtime mode** *live* (see below),
3. decrypts the **Sovereign** ones with the workspace key, and
4. composes their full bodies into a **delimited skills section** of the system
   context — kept **separate** from the agent's persona `system_prompt`
   (ADR-0062: skills are *injected context*, not baked into the persona).

The skills block is sent as a stable, prompt-cacheable prefix (an Anthropic
`cache_control` system block / a leading OpenAI system message), so the
per-run token cost of full-body injection is softened.

---

## The two modes

| Mode | What happens | Trade-off |
|------|--------------|-----------|
| 🛡️ **Sovereign** *(default)* | The platform composes the skill's **full body** into each run. The skill is **never handed to the vendor as a stored object** — only sent as ephemeral per-request context. Vendor-neutral. | Full body in context each run (metered, cache-softened). |
| ⚡ **Native** *(later release)* | The platform uploads the skill **once** to the agent's LLM vendor and references it by id (vendor progressive disclosure + sandboxed scripts). | Cheaper per run, but a **persistent off-platform copy** lives on the vendor, coupled to that vendor. |

In this release only **Sovereign** is wired. The `runtime_mode` column and the
RBAC cap ship now; the Native toggle in the editor is shown **disabled**
("coming soon").

---

## Choosing a mode

Collective admin cost policy form and skill runtime mode.

![Collective admin cost policy form and skill runtime mode](images/runtime-skill-injection-admin-cost-policy.png)

- **Per skill** — a runtime-mode control in the skill editor (Sovereign default).
- **Per Partner** — a default for new skills, under *Workspace settings → Details → Skills*.
- **Per collective** — a collective admin can set the collective **Sovereign-only**
  from *Admin → Cost policy → Skill runtime mode*. This is enforced as an RBAC
  cap (the `skill:set-native` permission), not a bespoke policy table.

### Live, fail-closed resolution

The skill stores the Partner's **chosen** mode (intent) — **never a pre-resolved
value**. The **effective** mode is resolved at run-prep:

> `effective = chosen`, **capped** by whether the collective currently grants
> `skill:set-native` → **fail closed to Sovereign** if it does not (or if the
> check errors).

So a collective flipping *Sovereign-only* takes effect on the **very next run** —
no stored state, no sweep. A skill a Partner marked Native is silently composed
in as Sovereign the moment its collective revokes the grant.

---

## Walkthrough

The E2E creates an LLM agent and a skill whose body forces a distinctive token
(`PANGOLIN`) into every answer, then proves the agent's answer reflects the
skill only while it is enabled:

```bash
# Create an LLM agent (has a system_prompt → real model path)
collective workspace agent create -name skill-canary \
  -prompt "You are a terse assistant. Answer in one short sentence."

# Create a skill that forces an output rule, then enable it on the agent
collective plugin create -name canary-advisor
collective plugin skill create -plugin <id> -name pangolin-rule -body-file rule.md
collective plugin skill attach -agent <agent_id> -skill <skill_id>
```

With the skill enabled, the agent's answer contains `PANGOLIN`; detach it and the
token disappears on the next run — the resolution is live, with no stored state.

> **Note:** the answer-reflection steps need a real model, so they run only when
> the gateway has `ANTHROPIC_API_KEY` set
> (`ANTHROPIC_API_KEY=… make test-e2e-60`). On the canned dev path the chapter
> still proves the wiring (skill enabled, `runtime_mode` defaults to
> `sovereign`).

---

## Security properties

| Property | Mechanism |
|----------|-----------|
| Skill stays on-platform (Sovereign) | Full body sent as ephemeral per-request context only; never stored vendor-side |
| Body decryption at run-prep | AES-256-GCM per-workspace key (ADR-0062), decrypted in-process on the dispatch path |
| Persona / skill separation | Skills composed into a distinct system block, never concatenated into the owner-authored `system_prompt` (ADR-0062) |
| Collective Sovereign-only guarantee | `skill:set-native` RBAC grant; resolved live each run, fail-closed (ADR-0015/0089) |
