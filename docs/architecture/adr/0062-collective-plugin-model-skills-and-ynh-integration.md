# ADR-0062: Collective Plugin Model — Skills, YNH Integration, and Workspace Git Endpoint

**Status:** Accepted
**Implementation:** Implemented
**Date:** 2026-05-27
**Supersedes:** —
**Superseded by:** —
**Note (2026-12-22):** the address in §4 and §5 has changed. It names one plugin,
`/git/<collective>/<workspace>/<plugin id>`, so a workspace with several plugins can install each
of them. The collective part must be the slug of the token's collective. The address without a
plugin id answers 404 and says to copy the address from the plugin's page.
**Note (2027-01-01, [ADR-0198](0198-an-access-token-that-only-runs-evals.md)):** a new token's scope
is checked, and a third scope, `evals:run`, opens the gateway's eval run routes and not the git
address.

## Context

Phase 4 Track D requires Partners to create, manage, and attach skills to their
agents, configure YNH harnesses from the web, browse a skill library, and
download their agent configuration to run locally. The platform currently has no
concept of skills or plugins — an agent has a `system_prompt`, `response_field`,
`classification`, and `runtime_url`, nothing more.

Three prior ADRs set the constraints this decision must respect:

- **ADR-0025** — build on YNH, don't reinvent. The Collective is the cooperative
  layer; YNH is the execution layer. Skills follow the agentskills.io spec.
- **ADR-0038** — agents have a `runtime_url` for partner-hosted runtimes. Skills
  compose with the platform-hosted invocation path, not replace it.
- **ADR-0014** — fail-closed ACLs. Skills inherit the access model of the agents
  they're attached to; no new ACL surface at the skill level.

Two PRD requirements drive the security shape:

- **NFR6** — all data encrypted at rest and in transit.
- **NFR8** — agent training data isolated per collective — no cross-tenant leakage.
- **NFR12** — downloadable plugins cryptographically verified at distribution time.
- **FR65** — download permission verified at distribution time, separate from
  runtime enforcement.
- **FR3** — Partners can maintain multiple skill domains with independent access
  policies (Marcus: event planning open, private events under strict access controls).

The per-collective encryption boundary is explicitly rejected: a single key
covering all Partners' skills in a collective would mean a compromised key
exposes every Partner's professional knowledge. A Partner's skills can include
sensitive, domain-specific expertise (private event planning, translation work)
that must be isolated even from other collective members.

## Decision

### 1. The Plugin is the unit of ownership

A **plugin** is a named bundle owned by a workspace. It contains one or more
agents (personas) and one or more skills. The plugin is the unit that gets
downloaded, versioned, and assembled into a YNH harness.

```
plugins
  id, collective_id, workspace_id, name, description, version, created_at

agents  (gains plugin_id FK, nullable for backward compat)
  plugin_id → plugins.id

skills
  id, plugin_id, name, description
  body_encrypted BYTEA   -- AES-256-GCM ciphertext
  body_iv        BYTEA   -- 12-byte GCM nonce
  created_at, updated_at

agent_skills
  agent_id, skill_id, enabled BOOLEAN
  -- which skills are active on which agent within a plugin
```

Agents without a `plugin_id` continue to work unchanged — the plugin model is
additive, not a migration of existing agents.

The `is_primary` concept is a UX/assembly flag, not a schema column. The
agent listed first in the plugin's agent list is treated as primary for
`AGENTS.md` generation. No new field needed.

### 2. Skills are context blocks, not system prompt replacements

When a platform-hosted agent is invoked, active skills are injected as
additional context alongside the conversation — **not** merged into or
prepended to `system_prompt`. The `system_prompt` remains the agent's primary
behavioural definition, unchanged. This preserves backward compatibility for
all existing agents and keeps the two concerns separated: system_prompt is
the persona framing, skills are the knowledge modules.

The gateway resolves active skills for the agent (`agent_skills WHERE enabled =
true`), decrypts their bodies using the workspace key, and passes them as
context blocks in the invocation request to the concierge.

### 3. Per-workspace encryption

Each workspace has a dedicated AES-256 encryption key stored in a
`workspace_keys` table (or an external KMS in production). Skill bodies are
encrypted with the workspace key at write time and decrypted only at invocation
time or download time.

```
workspace_keys
  workspace_id  (FK → workspaces)
  key_ciphertext BYTEA   -- master key, itself encrypted with collective root key
  algorithm      TEXT    -- 'AES-256-GCM'
  created_at, rotated_at
```

The collective root key is an environment secret (`COLLECTIVE_ROOT_KEY`). The
two-level scheme (root key encrypts workspace keys; workspace keys encrypt skill
bodies) means:

- Compromising one workspace key exposes only that workspace's skills
- Key rotation per workspace is independent
- The root key never touches skill content directly

Skills are **private to the workspace** by default. Sharing happens at the
agent level via the existing RBAC/ACL system (ADR-0014). A Partner does not
share a skill — they share an agent whose active skills shape its responses.

### 4. Partner Workspace as authenticated git endpoint

Each Partner Workspace is exposed as an authenticated git repository via the
smart HTTP protocol, implemented using `go-git`. The endpoint is:

```
https://<collective-host>/git/<partner-username>/<workspace-slug>
```

Authentication uses **Collective-issued PATs (Personal Access Tokens)**:

```
partner_tokens
  id, partner_id, name, token_hash (bcrypt), scope, created_at, last_used_at, expires_at
```

The token is shown once at creation and never stored in plaintext. Scope for
git read access: `git:read`.

When a git client (YNH) fetches from this endpoint:
1. PAT is validated against `partner_tokens`
2. ACL check: does the authenticated partner have access to the requested
   plugin's agents?
3. Skill bodies are decrypted from the workspace key and materialised as
   virtual git objects — the git tree is assembled in memory from DB records,
   not stored on disk
4. Response is served as standard git pack protocol

This means `ynh install` and `ynh run` work with standard git credential
helpers — no YNH protocol changes needed.

For **public plugins** (open ACL), the git URL can be used without a PAT.
For **private plugins** (restricted ACL), the PAT gates fetch at the git
transport layer, satisfying FR65.

### 5. YNH assembly

A Partner's `plugin.json` references their workspace git endpoint:

```json
{
  "name": "gardening-advisor",
  "version": "1.0.0",
  "includes": [
    {
      "git": "https://collective.example.com/git/priya/workspace",
      "pick": [
        "agents/gardening-advisor",
        "skills/leaf-diagnosis",
        "skills/planting-calendar"
      ]
    }
  ]
}
```

YNH resolves the includes, authenticates with the stored PAT, and assembles
the harness locally. An `AGENTS.md` is auto-generated at assembly time
identifying the primary agent and active skills.

NFR12 (cryptographic verification): the `plugin.json` bundle served at
`GET /v1/agents/{id}/bundle` is signed with the collective's signing key
(ADR-0032). The recipient can verify against `/v1/.well-known/jwks.json`.

### 6. Platform agent-builder agent

A new platform-level agent, `agent-builder`, is owned by the collective
operator (not any Partner workspace). It has skills:

- `create-plugin` — walks a Partner through naming and describing a new plugin
- `create-skill` — elicits expertise from the Partner and generates a valid
  SKILL.md body
- `create-persona` — assembles the agent definition referencing the plugin's
  skills

The Concierge detects "I want to create an agent / describe what I know" intent
and hands off to `agent-builder`. The `agent-builder` calls registry write
endpoints to persist the plugin, skills, and agent records. This satisfies
FR12 (guided conversational skill elicitation).

### 7. Web surface

Skills are surfaced **inside the agent detail page**, not as a separate nav
item. Partners navigate to their agent; the plugin context is a section on that
page. The UX narrative is "give my agent some skills" — the word "plugin" does
not appear in the UI.

The agent detail Skills section:
- Lists active skills with enable/disable toggle
- "Create a skill" — inline EasyMDE editor, saves encrypted to registry
- "Add from library" — browse collective skill library (published skills from
  other agents' open plugins)
- "Describe what you know" — hands off to `agent-builder` via the Concierge

The Agents list page gains a "Build a new agent" primary action that also
routes to `agent-builder`.

The agent detail Download section gains "Download as YNH harness" — produces a
`plugin.json` + `AGENTS.md` bundle signed per NFR12.

PAT management lives under workspace settings: create, name, scope, revoke.

## Consequences

**Positive:**
- Skills follow the agentskills.io spec exactly — no new format invented
- YNH integration requires no YNH changes — authenticated git includes are
  already supported
- Per-workspace encryption isolates sensitive professional knowledge; a
  compromised workspace key cannot expose another Partner's skills
- Existing agents are unaffected — plugin_id is nullable, additive migration
- The "give my agent some skills" UX narrative maps to what Partners already
  understand about agents

**Negative:**
- go-git HTTP server is new surface — needs security review, integration tests
- PAT management is a new platform concept (issuance, revocation, scoping)
- Two-level key encryption adds operational complexity (root key rotation,
  workspace key rotation)
- The virtual git object assembly (DB records → git pack) is non-trivial to
  implement correctly and test
- `agent-builder` platform agent bootstrapping is a chicken-and-egg problem —
  it must be seeded by the operator, not created through its own flow

**Migration:**
- `plugin_id` added as nullable FK on `agents` — no existing agent breaks
- New tables: `plugins`, `skills`, `agent_skills`, `workspace_keys`,
  `partner_tokens`
- Existing `collective publish` flow (Tutorial 16) extended to include active
  skills in the bundle

## Alternatives considered

- **Skills replace system_prompt.** Rejected — breaks all existing agents; the
  separation of persona framing (system_prompt) from knowledge modules (skills)
  is cleaner.
- **Per-collective encryption.** Explicitly rejected — catastrophic blast radius.
  A single key covers all Partners' sensitive professional knowledge.
- **Pre-built harness bundles stored on disk.** Rejected — stale on skill
  change; the virtual git object approach is always current and doesn't require
  a separate storage layer.
- **Bespoke download endpoint instead of git.** Rejected — YNH already speaks
  git; reusing the protocol means no YNH changes and standard tooling works.
- **Skills as a flat pool per workspace (not per plugin).** Rejected — the
  plugin model maps to YNH's structure and gives the right ACL boundary (plugin
  ACL inherits from its agents).
- **JWT authentication for git endpoint.** Rejected — JWTs are short-lived and
  standard git credential helpers cannot refresh them mid-session. PATs are the
  industry-standard solution for self-hosted git authentication.

## References

- [ADR-0025 — Build on YNH for plugin distribution](./0025-build-on-ynh-for-plugin-distribution.md)
- [ADR-0038 — Partner-runtime dispatch](./0038-partner-runtime-dispatch-and-inbound-call-token.md)
- [ADR-0032 — Collective signing key + call-token minting](./0032-collective-signing-key-and-call-token-minting.md)
- [ADR-0014 — Multi-collective tenant isolation](./0014-multi-collective-tenant-isolation-in-code.md)
- [agentskills.io specification](https://agentskills.io/specification)
- [domain/partner-workspace/README.md](../../../domain/partner-workspace/README.md)
- PRD FR3, FR12, FR65, NFR6, NFR8, NFR12
