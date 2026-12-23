# ADR-0164 — Audit trail for platform-scoped LLM catalogue & model-admin mutations

**Status:** Accepted
**Implementation:** Done — migration, gateway store/helper/handlers, unit tests, e2e (chapter 57).
**Date:** 2026-07-05
**Amended:** 2026-12-21: the gate is keyed by collective and partner id and no migration seeds a grant (ADR-0150). Where the text below says otherwise, this amendment applies.
**Builds on:** ADR-0150 (platform model admin — the role that gates these mutations), ADR-0151 (platform-default model), ADR-0149 (retire-llm-model — the catalogue mutations), ADR-0019 (ACL audit snapshots — the before/after JSONB pattern this mirrors)
**Relates:** admin Models tab (`/admin#models`); 0.6-closeout H4 (#426)

---

## Context

The platform model admin (ADR-0150) is the platform-level authority — above any
single collective's admin — that gates the cross-collective-sensitive LLM
operations: retire / un-retire / set-replacement / add a catalogue model
(ADR-0149/0150), set the platform-default model (ADR-0151), and grant/revoke
the role itself (ADR-0150). That gate is **already fail-closed**: only a stored grant
passes it, non-operators (even a collective admin) get 403,
and the last-admin revoke is refused. ADR-0150 gates those
endpoints with `requirePlatformModelAdmin`. There
is deliberately **no separate `platform_operator` role**: `platform_model_admin`
*is* that authority, and ADR-0150 §Consequences explicitly warns against standing
up a second single-purpose admin table for the next platform-wide need.

Neither ADR-0150 nor ADR-0151 includes an **audit trail**: a durable record of
*who* made a grant, revoke, retire or platform-default change, *when*, and *what
changed*. `platform_model_admins.granted_by/at` captures only the current grant.
For a security-gating role the gate says *who may*; the audit says *who did*.

## Decision

**1. One append-only table — `platform_model_audit` — mirroring ADR-0019's
before/after snapshot shape, at platform scope.**

```sql
CREATE TABLE platform_model_audit (
  id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  actor        TEXT        NOT NULL DEFAULT '',   -- the platform-admin username
  action       TEXT        NOT NULL,              -- retire_model | unretire_model | …
  target       TEXT        NOT NULL DEFAULT '',   -- model id / vendor:model / grantee username
  before_state JSONB       NOT NULL DEFAULT '{}',
  after_state  JSONB       NOT NULL DEFAULT '{}',
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

`actor` is the username in the caller's JWT, recorded for people reading the
trail. *(Amended 2026-12-21.)* It is not what the gate matches: a grant is keyed
by collective and partner id (ADR-0150), and `grant_admin` and `revoke_admin`
rows record both ids in their before/after state. A username is unique only
within one collective, and `actor` is empty if the token carries no username
claim. No `collective_id` column: these are platform-wide facts, so this is
deliberately a standalone table, **not** a row shape bolted onto the
collective-scoped `acl_changes` (ADR-0019).

**2. Every gated mutation writes exactly one record on success.** The seven
audited verbs are exactly the `requirePlatformModelAdmin`-gated operations plus
the role's own grant/revoke: `create_model`, `retire_model`, `unretire_model`,
`set_replacement`, `set_platform_default`, `grant_admin`, `revoke_admin`. A
refused mutation (403 gate, 409 duplicate-create, last-admin-revoke) writes
**nothing** — audit records a *change that happened*, never an attempt.

**3. `before_state`/`after_state` capture the delta.** Where the prior value is
cheaply at hand it is a genuine before/after (`set_platform_default` snapshots
the old vs new `(vendor, model)`; `grant_admin`/`revoke_admin` record the
admin-bit flip). For the model-lifecycle toggles the record captures the applied
result (`{"retired": true}`) and the target model id — sufficient for who/what/
when, which is the security-critical core. Fuller prior-row snapshots (ADR-0019
does this for ACLs) are a later enrichment the table shape already supports.

**4. The write is best-effort at the call site, never blocking.** The mutation
it audits has already committed by the time the audit insert runs, so a failed
insert is logged at `Error` (an operator can alarm on it) and the request still
succeeds — the same "a hiccup degrades, never blocks" posture ADR-0119 §6 uses
throughout the LLM path. A single `auditModelAction` helper on the gateway server
owns actor-resolution + JSON marshalling + the log-on-error, so each handler adds
one line. A nil audit store (unconfigured) is a silent no-op.

**5. No new gate, no new role, no bootstrap change.** This ADR adds *observation*
only. The platform-model-admin gate and its bootstrap (ADR-0150 Decisions 2 and
3: keyed by account, first grant by an operator command) remain the sole
authority path. Reversible:
the whole feature is one table + append calls; dropping the table removes the
trail without touching any gate or mutation.

## Consequences

**Positive**
- Adds the durable who/when/what record for platform model admin actions.
- Reuses ADR-0019's before/after JSONB idiom and ADR-0150's platform scope — no
  new concept.
- Purely additive and fail-open on the audit path (never blocks a mutation),
  fail-closed on the authz path (unchanged) — the two concerns stay separate.

**Costs / deferred**
- **The audit write is not in the mutation's transaction.** A DB failure in the
  narrow window after a mutation commits but before its audit insert would drop
  that one record (logged at `Error`). Folding each insert into its mutation's
  own transaction is the stronger follow-up; this slice keeps who/what/when
  durable first, matching the minimal-slice scope of #426.
- **Model-lifecycle before-states are the applied delta, not a full prior row
  snapshot.** Honest for who/what/when; a fuller ADR-0019-style snapshot is a
  later enrichment on the same columns.
- **No UI surface yet.** The trail is queryable (`ListPlatformModelAudit`, newest
  first) and asserted in e2e, but the admin Models tab does not render it. A
  read-only "recent platform actions" card is a natural, separate follow-on.
- **`actor` is a username, not an account id.** Grant and revoke rows also record
  the collective and partner ids (ADR-0150).
