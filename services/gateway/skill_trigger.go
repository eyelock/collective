// Trigger-eval logic (ADR-0142, S4). A trigger eval measures whether a skill's
// description causes it to be selected when presented alongside decoy descriptions
// and a realistic user prompt. This file owns the pure functions: prompt
// construction, verdict parsing, decoy generation prompts, and scoring. The
// worker leg that calls these lives in skill_silver_worker.go; the HTTP handler
// for description improvement lives in skill_silver.go.
package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// ---------------------------------------------------------------------------
// Result shapes.
// ---------------------------------------------------------------------------

// triggerCaseResult is one prompt's verdict from the trigger judge.
type triggerCaseResult struct {
	Prompt   string `json:"prompt"`
	Selected bool   `json:"selected"` // judge picked this skill for the prompt
	Evidence string `json:"evidence"`
}

// triggerSummary is the aggregate trigger result stored in benchmarkDoc.Trigger.
type triggerSummary struct {
	Score  float64             `json:"score"`  // correct selections / total
	Passed bool                `json:"passed"` // cleared the threshold
	Cases  []triggerCaseResult `json:"cases"`
	Decoys []string            `json:"decoys"` // descriptions used as decoys (for auditability)
}

// ---------------------------------------------------------------------------
// Synthetic decoy generation.
// ---------------------------------------------------------------------------

// syntheticDecoyPrompt asks the LLM to generate 2–3 plausible-but-distinct
// skill descriptions that are similar in domain to the given skill but serve
// different, adjacent tasks — the near-misses that make the trigger test
// meaningful. The reply is parsed by parseSyntheticDecoys.
func syntheticDecoyPrompt(skillName, description string) string {
	return fmt.Sprintf(`You are generating test fixtures for evaluating skill routing accuracy.

Skill under test:
  Name: %s
  Description: %s

Generate exactly 3 descriptions for DIFFERENT skills that are in a similar domain
but serve distinct, adjacent tasks. These are "near-miss" decoys — they should
share vocabulary and domain context with the skill above, but a well-written
description should clearly NOT be selected for prompts that belong to the skill
above, and vice versa.

Reply with ONLY this JSON, no prose:
{"decoys":["description of decoy skill 1","description of decoy skill 2","description of decoy skill 3"]}`,
		skillName, firstN(description, 500))
}

// parseSyntheticDecoys extracts the decoy description strings from the model reply.
func parseSyntheticDecoys(reply string) []string {
	start := strings.Index(reply, "{")
	end := strings.LastIndex(reply, "}")
	if start < 0 || end < start {
		return nil
	}
	var parsed struct {
		Decoys []string `json:"decoys"`
	}
	if err := json.Unmarshal([]byte(reply[start:end+1]), &parsed); err != nil {
		return nil
	}
	out := make([]string, 0, len(parsed.Decoys))
	for _, d := range parsed.Decoys {
		if d = strings.TrimSpace(d); d != "" {
			out = append(out, d)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Trigger judge.
// ---------------------------------------------------------------------------

// triggerJudgePrompt builds the judge request for one eval prompt. The skill
// under test is always index 0; decoys follow. The judge picks the index of the
// skill it would invoke, or -1 if none apply.
func triggerJudgePrompt(thisDescription string, decoys []string, userPrompt string) string {
	var b strings.Builder
	b.WriteString("You are an AI agent routing layer deciding which skill (if any) to invoke.\n\n")
	b.WriteString("Available skills (0-indexed):\n")
	fmt.Fprintf(&b, "  0: %s\n", strings.TrimSpace(thisDescription))
	for i, d := range decoys {
		fmt.Fprintf(&b, "  %d: %s\n", i+1, strings.TrimSpace(d))
	}
	b.WriteString("\nUser request:\n  ")
	b.WriteString(firstN(userPrompt, 800))
	b.WriteString("\n\nWhich skill would you invoke for this request? ")
	b.WriteString("Reply with ONLY this JSON, no prose:\n")
	b.WriteString(`{"index": 0, "evidence": "one-sentence reason"}`)
	b.WriteString("\nUse index -1 if no skill applies.")
	return b.String()
}

// triggerVerdict is the judge's parsed reply.
type triggerVerdict struct {
	Index    int    `json:"index"`
	Evidence string `json:"evidence"`
}

// parseTriggerVerdict extracts the judge's verdict from a model reply.
// ok=false when no parseable JSON is found.
func parseTriggerVerdict(reply string) (triggerVerdict, bool) {
	start := strings.Index(reply, "{")
	end := strings.LastIndex(reply, "}")
	if start < 0 || end < start {
		return triggerVerdict{}, false
	}
	var v triggerVerdict
	if err := json.Unmarshal([]byte(reply[start:end+1]), &v); err != nil {
		return triggerVerdict{}, false
	}
	return v, true
}

// scoreTrigger computes the fraction of prompts on which the judge correctly
// selected the skill under test (index 0). Unparseable verdicts count as misses.
func scoreTrigger(results []triggerCaseResult) float64 {
	if len(results) == 0 {
		return 0
	}
	var correct int
	for _, r := range results {
		if r.Selected {
			correct++
		}
	}
	return evals.Round2(float64(correct) / float64(len(results)))
}

// ---------------------------------------------------------------------------
// Description improve — candidate generation prompt.
// ---------------------------------------------------------------------------

// improveCandidatesPrompt asks the LLM to draft 2–3 improved descriptions for
// a skill given its current description, advice findings, and body excerpt.
func improveCandidatesPrompt(skillName, currentDesc string, adviceHints []string, body string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are an expert at writing skill descriptions for AI agents.\n\n")
	fmt.Fprintf(&b, "Skill name: %s\n", skillName)
	fmt.Fprintf(&b, "Current description:\n  %s\n\n", currentDesc)
	if len(adviceHints) > 0 {
		b.WriteString("Known issues with the current description:\n")
		for _, h := range adviceHints {
			fmt.Fprintf(&b, "  - %s\n", h)
		}
		b.WriteString("\n")
	}
	b.WriteString("Skill body (excerpt):\n")
	b.WriteString(firstN(body, 2000))
	b.WriteString("\n\nWrite 3 improved candidate descriptions. Each must:\n")
	b.WriteString("- Say WHEN to use this skill (not just what it does)\n")
	b.WriteString("- Be specific about the task and trigger context\n")
	b.WriteString("- Stay under 300 characters\n")
	b.WriteString("- Use imperative phrasing (\"Use this skill when...\")\n\n")
	b.WriteString("Reply with ONLY this JSON, no prose:\n")
	b.WriteString(`{"candidates":["candidate 1","candidate 2","candidate 3"]}`)
	return b.String()
}

// parseImproveCandidates extracts the candidate descriptions from the model reply.
func parseImproveCandidates(reply string) []string {
	start := strings.Index(reply, "{")
	end := strings.LastIndex(reply, "}")
	if start < 0 || end < start {
		return nil
	}
	var parsed struct {
		Candidates []string `json:"candidates"`
	}
	if err := json.Unmarshal([]byte(reply[start:end+1]), &parsed); err != nil {
		return nil
	}
	out := make([]string, 0, len(parsed.Candidates))
	for _, c := range parsed.Candidates {
		if c = strings.TrimSpace(c); c != "" {
			out = append(out, c)
		}
	}
	return out
}
