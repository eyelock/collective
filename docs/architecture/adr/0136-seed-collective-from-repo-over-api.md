# ADR-0136: Seed a collective from the repo over the HTTP API

- **Status:** Proposed
- **Date:** 2026-06-26
- **Follows:** [ADR-0134](0134-collectives-own-workspaces.md) (collectives own a workspace)
- **Relates:** ADR-0094 (caller-pays / owner_scope), ADR-0109 (agent ownership transfer), ADR-0062 (skills are workspace-scoped, encrypted per workspace key)

## Context

ADR-0134 gave every collective its own workspace (`__collective__`, `owner_scope='collective'`) holding **collective-owned agents** and the **skills they compose**. The repo's `.agents/plugins/collective-starter` is the source of truth for that starter content; two consumers share it — a checkout-able Claude Code plugin, and the collective's seeded fixtures.

The seeder that lands that content (`tools/provision-partner` `seed-fixtures`) is **direct-to-DB**:

- It needs the Postgres DSN **and** `COLLECTIVE_ROOT_KEY`, because it encrypts skill bodies itself (re-implementing the registry's AES-256-GCM + key-wrapping in `collective_workspace.go`).
- That is fine for **dev** (`make dev-fresh`) and for **on-box first provision** (the DB and root key are both local there).
- But for seeding a **remote, running** collective it forces a break-glass ritual: an SSM port-forward to Postgres **plus** fetching the installation's real root key from SSM. Seed with the wrong root key and you write skills the registry can never decrypt — a silent, nasty footgun.

The question this ADR answers: *is there an HTTP API to operate on these entities remotely, so we don't need DB access or the root key on the client?*

## Investigation (registry HTTP API)

Mapping the registry surface for each entity:

| Entity | Endpoint | Can target `__collective__`? | Encryption / notes | Permission |
|---|---|---|---|---|
| Workspace | `POST /v1/workspaces` | **No** — `validSlug` rejects the reserved slug (by design) | `__collective__` already exists post-provision; readable by slug | — |
| Plugin | `POST /v1/workspaces/{slug}/plugins` | Yes | resolves by workspace id | `plugin:write` |
| Skill (create) | `POST /v1/plugins/{id}/skills` | Yes | **body encrypted server-side** (`skills.Encrypt` with registry keyStore) — client sends plaintext | `agent:manage_collective` for a collective workspace |
| Skill (update/delete) | `PUT`/`DELETE /v1/skills/{id}` | Yes | workspace-scoped | `agent:manage_collective` |
| Agent (create) | `POST /v1/workspaces/{slug}/agents` | **Partner-only** — see gap | hardcodes `owner_scope='partner'`, `owner_partner=caller` | `agent:create` |
| Agent ACLs | `PUT /v1/agents/{id}/acls` | Yes — `subject='collective'` is valid | — | `agent:manage_collective` for collective agents |
| Agent skills | `POST`/`DELETE /v1/agents/{id}/skills` | Yes | — | `agent:manage_collective` for collective agents |

**Server-side encryption (decisive):** `handleCreateSkill` calls `skills.Encrypt(ctx, wsUUID, []byte(req.Body), s.keyStore)` — the caller POSTs **plaintext**; the registry owns the workspace key and encrypts. **A remote API client never needs `COLLECTIVE_ROOT_KEY`.**

**The one gap:** `createAgentRequest` has no `owner_scope` field and `CreateAgent` always inserts `owner_partner=caller` (→ `owner_scope` defaults to `'partner'`). There is **no API path that creates a collective-owned agent**. Everything else needed for a remote repo→collective seed already exists and is RBAC-gated.

## Decision

**1. Expose collective-owned agent creation on the API, gated by `agent:manage_collective`.**

- `services/registry/workspace_agents.go`: add `OwnerScope string` to `createAgentRequest` (default `"partner"`). When `"collective"`, require `agent:manage_collective` at collective scope before proceeding; reject any other value.
- `services/registry/workspace_store.go` (`CreateAgent`): when scope is collective, persist `owner_scope='collective'`, `owner_partner=NULL`, and `workspace_id=`the collective workspace id (the ADR-0134 CHECK requires collective agents to carry a workspace_id). Default path is unchanged → **zero behaviour change for existing partner callers**.
- The update/ACL/skill-attach paths already gate on `agent:manage_collective` for collective agents — no change.

No schema change: the columns and CHECK constraints already support collective agents (ADR-0134).

**2. Make `tools/platform-sync/sync.py` the remote repo→collective seeder over HTTPS.**

- Read agent deploy config (`skills:`, `acl:`, `classification:`, `response_field:`, `risk_level:`) from the **agent `.md` frontmatter** — the **same single source** the Go seeder uses. Drop the `platform.json` notion entirely (it never existed in-tree and would be a second source of truth).
- Target the `__collective__` workspace explicitly.
- Flow: ensure plugin → upsert skills (POST plaintext; server encrypts) → create/update collective agents (`owner_scope='collective'`) → `PUT` ACLs (`subject='collective'`) → attach skills.
- Auth: a **collective-admin token** carrying `agent:manage_collective`. **No root key, no DB tunnel.**
- **Additive** (upsert by name), never prune — per the standing decision that `__collective__` is a multi-writer space (repo + platform seeding + admin-promoted agents). The repo only ever adds/updates *its own* artifacts.

**3. Keep the Go direct-DB seeder for dev + on-box first provision.** It runs where DB and root key are already local. Both paths converge on the same repo frontmatter as the source of truth.

## Consequences

- Remote seeding becomes one command, no SSM-to-Postgres and no root key:
  ```
  REGISTRY_URL=<registry base> COLLECTIVE_CONFIG_DIR=<admin token dir> \
    python3 tools/platform-sync/sync.py .agents/plugins/collective-starter \
      --workspace __collective__ --apply
  ```
- **Reachability caveat:** the registry is **internal-only** today (gateway + Keycloak are the public faces via Caddy; registry is not exposed). So the API seed still needs network access to `registry:7101` — via a lightweight **SSM port-forward to 7101** (far cheaper than DB access + no root key), *or* a deliberately-exposed, RBAC-gated admin route. Decide this separately; do **not** expose registry write routes publicly by default.
- Security posture is unchanged in spirit: collective-owned writes stay behind `agent:manage_collective`. We are exposing a create path the governance flows (ADR-0109) already imply.
- Effort: one small registry change + a `sync.py` rewrite to read frontmatter and target `__collective__`. No migration.

## Alternatives considered

- **Direct-DB only (status quo) for remote** — rejected: root-key footgun, DB tunnel, re-implemented crypto on the client.
- **`platform.json` for agent deploy config** — rejected: a second source of truth that drifts from the frontmatter the Go seeder already reads.
- **Expose registry publicly for seeding** — rejected as a default: keep registry internal; reach it via SSM port-forward or a narrowly-scoped admin route.
