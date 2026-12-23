# ADR-0081: Skill spec conformance (agentskills.io) at the platform boundary

**Status:** Accepted
**Implementation:** Implemented — `libs/skillspec` (pure, table-tested validator), enforcement at registry skill create/update (400 with field-keyed findings; warnings returned), enforcement at bundle export (422, blocks the whole bundle), agent-builder prompt note, E2E ch41 conformance steps.
**Date:** 2026-06-05
**Builds on:** ADR-0062 (the plugin/skill model — where SKILL.md bodies live, how bundles export), ADR-0025 (build on YNH; skills follow the agentskills.io spec)
**Superseded by:** —

## Context

ADR-0062 adopted the agentskills.io SKILL.md format and stated skills "follow the
agentskills.io spec exactly — no new format invented." But nothing *enforced* it.
A skill is stored decomposed — a `name` slug, a `frontmatter` JSONB object, and an
encrypted body — and reassembled into `SKILL.md` only at export. Until now any of
those parts could be malformed:

- a `name` with spaces or capitals (`Property Law`) — not a valid skill directory
- a missing `description` — the field a catalog uses for discovery
- an empty body — a skill with no instructions
- an overlong description, or a wrong-typed `license` / `metadata`

The failure mode that matters most is **silent**: the create succeeds, the skill
sits in the workspace, and the breakage only surfaces when a Partner runs
`ynh install` against the exported bundle and a downstream harness chokes on the
`SKILL.md`. The export is signed (NFR12) — so we'd be cryptographically vouching
for a broken artifact.

The agentskills.io rules are also the conformance set used by the YNH tooling
(`skill-artifact`'s `agentskills-spec.md`). We want one encoding of those rules,
shared across the two enforcement points, that is the spec in code.

## Decision

### 1. One pure package is the spec: `libs/skillspec`

A single I/O-free, table-tested package holds the conformance set. `Validate([]byte,
slug)` parses a full SKILL.md document; `ValidateParts(name, frontmatter, body,
slug)` validates the decomposed form the registry stores. Both return a `Result` of
structured `Finding`s (field + message + severity) and never panic on garbage. The
table test is exhaustive (~100% statement coverage) — changing a rule means changing
the table.

The conformance set:

| # | Rule | Severity |
|---|------|----------|
| R1 | Frontmatter block present and valid YAML | error |
| R2 | `name` present (frontmatter `name` wins, else the slug) | error |
| R3 | `name` is kebab-case `^[a-z0-9]+(-[a-z0-9]+)*$` | error |
| R4 | `name` ≤ 64 chars | error |
| R5 | `name` matches its directory/slug | error |
| R6 | `description` present and non-empty | error |
| R7 | `description` ≤ 1024 chars | error |
| R8 | Body present (non-empty after trim) | error |
| R9 | `compatibility` ≤ 500 chars (string or list of strings) | error |
| R10 | `license` is a string (when present) | error |
| R11 | `allowed-tools` is a string or list of strings (when present) | error |
| R12 | `metadata` is a mapping (when present) | error |
| R13 | Unknown top-level frontmatter key | **warning** |
| R14 | `description` > ~130 chars (catalog-budget guidance) | **warning** |

Length caps and naming come from the agentskills.io spec reference; the 64-char
name cap is the platform's adopted bound.

### 2. Unknown keys warn, never reject (forward-compat)

ADR-0062's frontmatter model round-trips unknown keys verbatim through JSONB so the
spec can gain keys without a migration. Rejecting unknown keys would break that
contract. So R13 is a **warning**: the key is kept and surfaced, never dropped and
never fatal. This is the deliberate "warn-don't-reject" posture for forward
compatibility.

### 3. Enforce at create/update — errors 400, warnings returned

The registry skill create (`POST /v1/plugins/{id}/skills`,
`POST /v1/workspaces/{slug}/skills`) and update (`PATCH /v1/skills/{id}`) handlers
validate before persisting:

- **Errors** → `400` with `{"reason": "<field>: <message>; …", "findings": [...]}`.
  `reason` is one honest line keyed by field (consumed by the web editor's existing
  error banner); `findings` is the structured list (consumed by the CLI / API).
- **Mechanically-fixable name** (R3 only, e.g. `Property Law`) is **auto-corrected**
  to kebab-case and re-validated, rather than rejected — the common typo is fixed,
  not punished.
- **Warnings** → the skill is saved and the warnings are returned on the success
  response (`"warnings": [...]`). The web skill editor surfaces them as a notice on
  the plugin page after the redirect.
- Update validates the **merged** values (patched fields over current), decrypting
  the current body when the patch omits it, so an edit can never leave a
  non-conformant skill behind.

### 4. Enforce at export — block the whole bundle (422)

Bundle assembly (`renderSkillMD` in the git/zip endpoint) validates each skill's
assembled `SKILL.md`. A skill with error-level findings **fails the whole bundle**
with `422 Unprocessable Entity` and an actionable message naming the skill and its
problems.

We reject the two weaker options:

- **Silently ship the broken skill** — defeats the signed-bundle guarantee; this is
  the exact failure mode to kill.
- **Silently exclude it with a manifest note** — the Partner attached the skill on
  purpose; dropping it quietly produces an agent that's missing knowledge with no
  loud signal. A loud, fixable failure is the honest choice.

Pre-validation rows (created before this ADR, or inserted out-of-band) are exactly
what this gate catches — better at export than at a downstream harness.

### 5. Agent-builder names the contract (minimal)

The `agent-builder` is prompt-only — it guides a Partner through the web wizard,
which hits the now-validated registry endpoints, so the gate already covers it. The
only change is a one-clause prompt note (new migration, not an edit of the immutable
one): the description is required and the name is tidied to kebab-case
automatically, so the builder neither over-coaches the name nor is surprised when
`Property Law` comes back as `property-law`.

## Consequences

**Positive:**
- One encoding of the spec, shared by both enforcement points and matching the YNH
  tooling's conformance set.
- A signed bundle can no longer carry a skill a harness would choke on.
- Honest, field-keyed errors; warnings never block but are never silent.
- Common name typos are fixed, not rejected.

**Negative:**
- Pre-existing non-conformant skills now fail export until fixed (intended — they
  were already broken; the gate makes it visible).
- Three skill-write paths and one export path each gained a validation call.

**Migration:** none for schema — this is validation, not a data-model change. One
seed migration updates the agent-builder prompt.

## Alternatives considered

- **Validate only at export.** Rejected — lets a broken skill sit in the workspace
  and surfaces the problem far from where it was created.
- **Validate only at create.** Rejected — doesn't catch out-of-band / legacy rows,
  which is precisely where a silent broken bundle comes from.
- **Reject unknown frontmatter keys.** Rejected — breaks ADR-0062's verbatim
  round-trip and forward-compat; warn-and-keep instead.
- **Exclude non-conformant skills from the bundle with a manifest note.** Rejected —
  quietly ships an agent missing knowledge the Partner attached on purpose.

## References

- [ADR-0062 — Collective plugin model: skills, YNH integration, workspace git endpoint](./0062-collective-plugin-model-skills-and-ynh-integration.md)
- [ADR-0025 — Build on YNH for plugin distribution](./0025-build-on-ynh-for-plugin-distribution.md)
- [agentskills.io specification](https://agentskills.io/specification)
- `libs/skillspec` — the conformance set in code
- Tutorial 41 — Skills + YNH Integration (the "what valid means" note)
