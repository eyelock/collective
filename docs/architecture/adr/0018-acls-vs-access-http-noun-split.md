# ADR-0018: HTTP noun split — `acls` (config) vs `access` (decision)

## Status

Accepted — 2026-05-22

## Context

During the C2 (Security UX) design review, three new endpoint shapes appeared alongside the existing /v1/agents/{id}/access:

- `POST /v1/agents/{id}/acls/preview` — diff a proposed ACL set
- `GET  /v1/agents/{id}/acls/effective` — flat list of Partners + effective level
- `GET  /v1/agents/{id}/acls/history` — audit trail
- `POST /v1/agents/{id}/access/test` — explained decision for a (caller, agent) pair

The original draft had `/v1/agents/{id}/acl_history` (snake_case, no `/acls` parent) and a mix of `acls` and `access` paths without explanation.

Two questions:
1. Why `access/test` and not `acls/test`?
2. Are `/acls/...` and `/access/...` two distinct nouns, or is this drift?

## Decision

They are **intentionally distinct nouns**.

- **`acls`** = the rule set (configuration). CRUD + audit on the ACL rows themselves: `GET /acls`, `PUT /acls`, `POST /acls/preview`, `GET /acls/effective`, `GET /acls/history`.
- **`access`** = the decision (output). Given the current rules, what would happen? `GET /access?caller=…` (Phase 1, gateway hot-path), `POST /access/test` (C2, explained-decision variant).

The Phase 1 `GET /access` was the original anchor — it's the gateway's resolution endpoint, returning "the decision." The C2 work added the explained variant under the same noun. Configuration questions live under `acls`; decision questions under `access`.

## Consequences

**Positive:**
- Future endpoints have a clear place: a rules-import endpoint goes under `/acls/`, a what-if simulator over multiple agents goes under `/access/`.
- The distinction surfaces in the CLI too: `collective workspace agent acl ...` (config verbs) vs `collective workspace agent access test ...` (decision verbs).
- Symmetry with familiar models (REST resources for state, query endpoints for derived data).

**Negative:**
- One more convention to learn — not obvious from the URL alone unless you know the split.
- The hot-path `GET /access?caller=…` looks like a query parameter abuse to a fresh reader; comments in the code explain.

## Alternatives considered

- **Single noun for everything (`/acls/*`).** Loses the distinction between "edit the configuration" and "ask the decision."
- **Single noun for everything (`/access/*`).** Same problem inverted.
- **Verb-style paths (`/v1/agents/{id}:check-access`).** Google API style; not idiomatic Go-HTTP-handler shape; adds path-parsing complexity.

## References

- [`services/registry/agent_acls.go`](../../../services/registry/agent_acls.go), [`agent_acls_c2.go`](../../../services/registry/agent_acls_c2.go)
