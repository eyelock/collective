# Skill evals

Eval-driven iteration for **both** skill trees — the dev harness under `.agents/skills/` and the
partner plugin under `skills/` — following
[agentskills.io/skill-creation/evaluating-skills](https://agentskills.io/skill-creation/evaluating-skills).

Each skill owns its test cases in `<skill-dir>/evals/evals.json`. This directory holds the runner,
which discovers suites across both trees.

## Why

A skill is only worth its context cost if it makes the agent measurably better at the task
than no skill at all. Evals answer that: run each case **with the skill** and **without any
skill** (the baseline), then grade both against assertions. The delta is the skill's value;
it also catches regressions when a skill drifts (the failure mode [ENH #317] documented).

## `evals.json` format

```json
{
  "skill_name": "collective-infra",
  "evals": [
    {
      "id": 1,
      "prompt": "A realistic user message — the kind of thing someone would actually type.",
      "expected_output": "Human-readable description of what success looks like.",
      "assertions": [
        "A specific, observable, gradable claim about the answer",
        "Another one — countable / checkable, not 'the answer is good'"
      ]
    }
  ]
}
```

Keep prompts realistic and varied; include at least one edge case per skill (a boundary or a
"can I shortcut this?" that the skill must push back on).

## Running

Safe by default — with no `--run` the runner only prints the plan (the exact `claude`
commands it would execute). No model calls, no token spend.

```bash
tools/skills-eval/run.sh                      # dry-run, all skills
tools/skills-eval/run.sh collective-infra     # dry-run, one skill
tools/skills-eval/run.sh collective-infra --run --grade           # execute + score
tools/skills-eval/run.sh collective-infra --run --grade --case 3  # just one case
tools/skills-eval/run.sh all --run --grade --model opus           # full sweep on opus
```

For each case the runner invokes headless `claude -p` twice:

- **with-skill** — the target skill's `SKILL.md` body is injected via `--append-system-prompt`,
  so it loads regardless of which tree it lives in.
- **baseline** — `--disable-slash-commands` turns off **all** skills, so the model answers
  from general knowledge of the repo only.

`--grade` adds an LLM-judge pass that scores each assertion PASS/FAIL with evidence.

Live runs use `--permission-mode bypassPermissions` and disallow mutating tools
(`Write/Edit/MultiEdit/NotebookEdit`) — a run can read the repo but not change it.

## Output

Results land under `tools/skills-eval/workspace/<skill>/<timestamp>/eval-<id>/` (gitignored),
mirroring the agentskills.io layout:

```
eval-3/
├── with_skill/    { output.txt, timing.json, grading.json }
└── without_skill/ { output.txt, timing.json, grading.json }
```

## Interpreting

- **Assertions that pass with-skill but fail baseline** are where the skill earns its keep —
  understand *which* instruction made the difference.
- **Assertions that pass in both** don't justify the skill; consider cutting that content.
- **Assertions that fail in both** mean a broken assertion or a genuine skill gap — fix before
  the next iteration.
- Watch `timing.json`: a skill that triples tokens for a small quality gain is a poor trade.

Then edit the SKILL.md, bump `metadata.last-verified`, and re-run. Stop when the with-skill
pass rate is high and the baseline delta is real.

## Caveats

- The baseline disables *all* skills, not just the one under test, so for prompts where two
  skills would both help, the measured delta slightly overstates a single skill's value. For
  these domain-specific prompts that overlap is minimal.
- This is a developer harness, not a CI gate (live model calls cost money and are
  non-deterministic). The deterministic CI gate for both trees is `make check-skills`
  (frontmatter, path references, evals structure, plugin manifest, and — for the partner
  plugin — `collective` CLI-verb drift). Run these evals by hand when you change a skill.

[ENH #317]: https://github.com/eyelock/collective/issues/317
