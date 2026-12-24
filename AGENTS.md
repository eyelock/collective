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
| `.agents/skills/collective-guide/` | the one skill for people **using** Collective. The `collective-guide` plugin (the manifests at the repository root) is this skill alone |
| `.agents/skills/` (the rest), `.agents/agents/` | for people **developing** Collective. The `collective-dev` plugin is the whole `.agents/` folder |
| `.agents/harness/plugin.json` | the `collective-dev` harness: sensors, profiles, focuses and included skills |
| `.agents/plugins/collective-*/` | the product plugins that ship to people using Collective |

The marketplace indexes are `.claude-plugin/`, `.cursor-plugin/`, `.github/plugin/` and
`.agents/plugins/marketplace.json`. `make check-skills` checks that they agree.
