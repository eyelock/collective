// classify_skill.ts — ADR-0159 slice 2 (#504): binds a brokered `interact`
// request to ONE of the target agent's enabled skills, so the gateway's
// skill-routing tier can apply that skill's own dial instead of falling back
// to the most-conservative-among-enabled-skills rule (slice 1).
//
// Two paths, kept deliberately cheap:
//   - a single-skill agent needs no classification at all — the answer is
//     free and certain (`classifyPrimarySkill` short-circuits before ever
//     touching the model).
//   - a multi-skill agent gets ONE cheap, constrained, tool-free LLM call
//     that must answer with an id from the list or "none" — never asked to
//     invent one.
//
// The gateway RE-VERIFIES whatever id comes back against the agent's actual
// enabled skills (main.go's verifyPrimarySkillHint) — this module's job is
// just to propose a reasonable hint, not to be a trust boundary.

import type { LLMProvider, NeutralUsage } from "./provider.js";

export interface SkillSummary {
  id: string;
  name: string;
  description: string;
}

export interface ClassificationResult {
  skillId?: string;
  usage?: NeutralUsage;
  model: string;
}

// buildClassifierPrompt lists each skill by id/name/description and asks for
// EXACTLY one id or the literal "none" — no prose, so parseClassifierReply
// can match it without an LLM-shaped parser.
export function buildClassifierPrompt(
  userText: string,
  skills: SkillSummary[],
): string {
  const listing = skills
    .map(
      (s) =>
        `- id: ${s.id}\n  name: ${s.name}\n  description: ${s.description || "(no description)"}`,
    )
    .join("\n");
  return `A user sent this request to an assistant: "${userText}"

The assistant has these skills enabled:
${listing}

Which ONE skill is this request primarily about? Reply with ONLY that skill's id, verbatim, and nothing else. If no skill clearly applies, reply with exactly: none`;
}

// parseClassifierReply matches the model's reply against the actual skill id
// list — never trusts free text as an id unless it's one of the ids offered.
// Falls back to a name match (models sometimes echo the name instead of the
// id despite instructions) before giving up.
export function parseClassifierReply(
  reply: string,
  skills: SkillSummary[],
): string | undefined {
  const trimmed = reply.trim();
  if (!trimmed || trimmed.toLowerCase() === "none") return undefined;
  const byId = skills.find((s) => s.id === trimmed);
  if (byId) return byId.id;
  const byName = skills.find(
    (s) => s.name.toLowerCase() === trimmed.toLowerCase(),
  );
  return byName?.id;
}

// classifyPrimarySkill is the entry point. Returns undefined (no hint, no
// call made) for zero enabled skills or when no representative user text is
// available. The deterministic one-skill shortcut never touches the model —
// it's the common case (most agents carry one skill) and it's free.
export async function classifyPrimarySkill(
  userText: string,
  skills: SkillSummary[],
  provider: LLMProvider,
  model: string,
): Promise<ClassificationResult | undefined> {
  if (skills.length === 0) return undefined;
  if (skills.length === 1) return { skillId: skills[0].id, model };
  if (!userText.trim()) return undefined;

  provider.start([
    { role: "user", content: buildClassifierPrompt(userText, skills) },
  ]);
  const completion = await provider.complete("", [], model, 30);
  return {
    skillId: parseClassifierReply(completion.text, skills),
    usage: completion.usage,
    model: completion.model,
  };
}
