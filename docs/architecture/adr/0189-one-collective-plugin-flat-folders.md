# ADR-0189: One user plugin, flat skill and agent folders

**Status:** Accepted
**Implementation:** Implemented (PR #167)
**Date:** 2026-12-24
**Supersedes:** ADR-0132 (the plugin layout), ADR-0136 (the starter content path), ADR-0177 (the plugin-seeded fixture home)
**Builds on:** ADR-0132, ADR-0134, ADR-0177

---

## Context

Skills and agents were split over three product plugins (`collective-partner`,
`collective-foundations`, `collective-starter`), each a folder of its own, beside the contributor
folders. The split existed so people could take one part without the rest. A marketplace user or a
ynh harness can now pick single skills, so the folders no longer pay for themselves.

## Decision

1. **All skills live in `.agents/skills/` and all agents in `.agents/agents/`.** There are no
   product plugin folders.
2. **One plugin is for people using Collective: `collective-guide`.** Its manifests at the
   repository root list every user-facing skill and agent, and no contributor one.
3. **`collective-dev` is the whole `.agents/` folder**, so it carries the user-facing ones too.
4. **The starter content is an explicit list** in `tools/provision-partner`, not a folder
   (replaces the path in ADR-0136).
5. **Every agent eval fixture lives in `tests/evals/agents/`**, the in-repo home of ADR-0177.
   `.agents/agents/` holds agent definitions only, so the plugin-seeded home is gone.

`collective-concepts` remains the one codified model of the platform (ADR-0132).

## Consequences

- Anyone with `collective-partner`, `collective-foundations` or `collective-starter` installed
  uninstalls it and installs `collective-guide`.
- A contributor's session loads the user-facing skills and agents as well as the contributor ones.
- A new skill or agent is user-facing unless `tools/skills-check.sh` names it as a contributor one,
  and the check fails until it is listed in the root manifests.
- Skills share one namespace, so their descriptions have to tell them apart. Trigger evals cover it.
- Claude Code users who installed only the model or only the starters now get all of them.
