# Collective

Instructions for working on this repository. For what Collective is, read `README.md`.

## Read first

- `CONTRIBUTING.md`: branching, sign-off, the quality gate, releases, service and API conventions,
  ADRs, tutorials and migrations. Its rules bind every change.
- `.agents/skills/collective-dev/SKILL.md`: the contributor entry point, and which other skill to open.
- `make help`: every build, test and run target. Use Make targets.

## Agent content

Everything this repository ships for agents is under `.agents/`:

| Path | What it is |
|---|---|
| `.agents/skills/`, `.agents/agents/` | every skill and agent, in flat folders (ADR-0189) |
| `.claude-plugin/`, `.cursor-plugin/` | the `collective-guide` plugin, for people **using** Collective: it lists the user-facing skills and agents |
| `.agents/.claude-plugin/`, `.agents/.cursor-plugin/` | the `collective-dev` plugin, for people **developing** Collective: the whole `.agents/` folder |
| `.agents/harness/plugin.json` | the `collective-dev` harness: sensors, profiles, focuses and included skills |

The marketplace indexes are `.claude-plugin/`, `.cursor-plugin/`, `.github/plugin/` and
`.agents/plugins/marketplace.json`. `make check-skills` checks that they agree.

A new skill or agent is user-facing unless `tools/skills-check.sh` names it in `DEV_SKILLS` or
`DEV_AGENTS`. List a user-facing one in both root manifests. What a collective is seeded with is a
separate list in `tools/provision-partner/seed_fixtures.go`. Skills share one namespace, so give a
new or changed description trigger evals (`evals/triggers.json`).
