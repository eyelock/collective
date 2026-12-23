---
name: agent-builder
description: Author plugins and skills for a Collective agent and attach them. Walks a Partner from creating a plugin, to drafting agentskills.io-format SKILL.md skills, to composing a system-prompt persona and attaching skills via the `collective plugin` CLI. Load this when a Partner says "I want to build a skill for my agent" / "create a plugin" / "give my agent a persona / skills".
---

# Author skills & personas for a Collective agent

This is the CLI authoring flow: **plugin → skills → persona**. It's the companion to the
web **Agent Builder** wizard (Agents → New agent) — the wizard *creates the agent*; this
skill *authors the plugin and skills you attach to it* and helps you write the system prompt.

Do the three parts in order. Each is a few `collective plugin` calls; your job is to elicit
good content and make sure the IDs flow correctly between steps.

## A. Create a plugin

A plugin is the container your skills live in.

1. Ask for a **slug-style name**: lowercase, hyphens only, no spaces (e.g. `code-reviewer`,
   `sql-helper`). Ask for a **one-sentence description** (≤120 chars — it shows in the directory).
2. Confirm both with the Partner, then create it:
   ```bash
   collective plugin create -name "<slug>" -description "<one-liner>"
   ```
3. Read the **plugin ID** from the output and show it plainly. Everything below needs it.

## B. Author a skill

Elicit the Partner's real domain knowledge — a skill built from generic LLM knowledge is worthless.

1. Ask **what task** the skill covers (one sentence) and for **five example questions** a user
   would ask that it should answer well. Push back if they're too vague or too broad — these
   pin the scope.
2. Draft a `SKILL.md` in agentskills.io format. It MUST start with YAML frontmatter:
   ```markdown
   ---
   name: <slug — lowercase, hyphens, matches nothing else in the plugin>
   description: <what it does AND when to use it — this is what triggers the skill>
   ---

   # <Imperative title — e.g. "Review Go code for security issues">

   ## Steps
   1. <Specific, actionable step.>
   2. <Specific, actionable step.>

   ## Gotchas
   - <Concrete failure mode, not generic advice.>
   ```
3. Show the full draft. Ask: "Does this capture it? Any steps missing or gotchas to add?"
   Incorporate feedback and repeat until they approve — never skip this.
4. Write the body to a file and create the skill (the body is the markdown; the description
   rides in `-frontmatter`):
   ```bash
   collective plugin skill create \
     -plugin <plugin-id> \
     -name "<slug>" \
     -body-file SKILL.md \
     -frontmatter '{"description":"<what it does and when to use it>"}'
   ```
5. Read the **skill ID** from the output. Ask whether they want another skill or to move to the
   persona. (`collective plugin skill list -plugin <plugin-id>` shows what's authored so far.)

## C. Compose a persona and attach the skills

The persona is the agent's system prompt — its identity and guardrails.

1. Ask **who the agent is for** and **what it should never do** (push for ≥2 concrete constraints).
2. Draft a system prompt, kept under ~200 words (concise prompts generalise better):
   - one role sentence — "You are a <role> that helps <audience> <goal>."
   - 3–5 numbered behavioural rules, each one imperative sentence.
   - one closing hard constraint — "Never <hardest boundary>."
3. Show it; iterate until approved.
4. Have the Partner create the agent in the web **Agent Builder** wizard (Agents → New agent),
   pasting the system prompt into the prompt step. Capture the **agent ID** once it's saved.
5. Attach each skill authored in part B — once per skill:
   ```bash
   collective plugin skill attach -agent <agent-id> -skill <skill-id>
   ```
   Confirm each attach succeeds. (`collective plugin skill detach -agent <id> -skill <id>` reverses it.)
6. Suggest they test the agent by asking it one of the five example questions from part B.

## Gotchas

- **Frontmatter is mandatory.** A drafted `SKILL.md` without the `name`/`description` block won't
  load — `description` is what makes the agent reach for the skill, so make it specific.
- **Steps must be imperative and concrete.** "Consider X" is not a step. Gotchas must be real
  failure modes, not generic warnings.
- **Never invent IDs.** Always read the plugin ID, skill ID, and agent ID from CLI / wizard output.
  The flow breaks silently if you guess.
- **Names are unique within their scope** — a plugin name within the workspace, a skill slug within
  the plugin. On a conflict, add a suffix (`code-reviewer-v2`).
- **Attached skills are live immediately** — no restart. Detach to remove one.
