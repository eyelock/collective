# ADR-0128: Promoting a private agent must not, by itself, make it visible

- Status: Accepted
- Implementation: Implemented
- Date: 2026-06-23
- Closes: #257
- Hardens: ADR-0109 (agent ownership transfer by nomination)
- Builds on: ADR-0094 (agent ownership scopes), ADR-0030 (ACL store), ADR-0099 (associate visibility)

## Context

ADR-0109 gave a partner an in-product path to offer their **own** agent up to
become collective-owned: the owner nominates (`POST /v1/agents/{id}/nominate`,
gated `agent:edit` at their workspace) and a `collective.admin` approves. ADR-0109
§2 deliberately chose **retain-not-rewrite** for the ownership flip — *"promotion
changes who owns the agent, not who may reach it"* — so approval re-scopes the
same row (`owner_scope='collective'`, `owner_partner=NULL`, `workspace_id=NULL`)
and the agent's ACLs carry over verbatim, keyed by the unchanged `agent_id`.

The follow-up risk (#257): a partner can **accidentally** nominate a **private**
agent — one with no shared grant (no `open`/`collective` ACL row; owner-only,
plus any partner-specific shares the owner deliberately minted). The security
property we want is that **promotion does not, by itself, confer visibility**: an
accidentally-promoted private agent stays non-viewable / non-readable /
non-invokable by everyone, and exposure is always a conscious, separate choice.

A verify-first pass confirmed the resolution layer already upholds this for the
**flip itself**:

- `Approve` (`agent_nominations_store.go`) updates only the `agents` row; it never
  touches `agent_acls`. A private agent's ACL set is therefore unchanged across
  the flip.
- `decideAccess` (`access.go`) grants only on a `partner:<caller>` row, the owner
  override, or an `open` row. After the flip `owner_partner` is `NULL`, so the
  owner override can no longer fire — a private agent becomes **strictly more
  closed**, never wider. No `open`/`collective` row is synthesised; no orphaned
  grant appears.

So the gap was not the flip but the **front door**: nothing made offering a
private agent up a deliberate act, and nothing told the owner that promotion is
the first step toward exposing it.

## Decision

### 1. Guard at nominate — exposure is a conscious choice

`handleNominateAgent` now determines whether the agent is **private** — it fetches
the agent's ACLs (`s.acl.ListACLs`) and treats it as private when no row has
subject `open` or `collective` (the shared-subject set, `agent_acls.go`
`validACLSubject`). The check is **subject-based, not level-aware** (an `open`
row of any level, even `denied`, counts as shared) — that matches the issue's
definition and is harmless either way, since a denied row stays denied across the
flip.

A private agent is refused (`409`, body `confirm_required: "confirm_expose"`)
**unless** the request carries `confirm_expose: true` (new field on
`nominateAgentRequest`). The refusal is worded so the owner understands that
promoting hands the agent to the collective — the first step toward exposing it.
The guard runs **after** the owner permission gate, so a non-owner never learns
an agent's private state, and before the nomination row is created, so a refusal
files nothing. The privacy predicate `agentIsPrivate` is a pure, unit-tested
helper.

### 2. Privacy preserved through approve — verified, unchanged

The retain-not-rewrite flip (ADR-0109 §2) is **correct as-is** and is left
untouched. This ADR adds the proof: a private agent that is nominated (with
confirmation) and approved is still closed afterward — no `open`/`collective`
row appears, no orphaned grant — and is non-invokable by another partner
(`/v1/agents/{id}/access` → `allowed:false`). Asserted end-to-end in
`tests/e2e/54-agent-ownership-transfer.sh` (T54.13–T54.17).

### 3. The review surface is not a side-channel — kept that way

The admin review queue (`handleListAgentNominations`) already returns metadata
only — name, description, the owner's rationale — never the system prompt, config,
or an ACL grant. A reviewer therefore **cannot** invoke or read the internals of a
private nominated agent before approval; they evaluate from metadata + rationale,
or the owner shares it first. We explicitly add **no** reviewer "try-grant" — that
would defeat the property. This is a deliberate non-change, recorded so a future
"let reviewers preview the agent" request is weighed against this decision.

## Consequences

- Promotion can never be the silent act that exposes a private agent: the flip
  doesn't widen ACLs, and offering one up now demands an explicit acknowledgement.
- The owner gets a clear signal: the web Promote form shows a private-agent notice
  and a required confirmation checkbox (driven by the same private predicate,
  mirrored client-side); the registry stays the authoritative guard.
- A partner-specific share (e.g. `partner:<uuid> full`) still counts as private
  for the guard — promoting it prompts for confirmation — and that grant is
  retained across the flip, so the conscious shares the owner made survive while
  no new collective-wide reach is created. Exposure remains an explicit ACL edit.
- One sharp edge, accepted: a name-collision refusal (ADR-0109) is checked before
  the privacy guard, so an un-promotable same-named copy reports the name clash
  rather than its private state — the more actionable reason, and it leaks nothing.
