# 0095 — Seeded template agents (copy-on-create)

- Status: Accepted
- Implementation: Implemented
- Date: 2026-06-07
- Depends on: ADR-0094 (collective-owned agent scope — the templates live there)
- Builds on: ADR-0017 (one workspace per partner), ADR-0015 (permission slugs), ADR-0091 (registry-checked permission)
- Relates: the rule that a partner never loses the ability to edit or hide their own copy

## Context

tell-me-a-joke and tell-me-a-secret are seeded once, into Kai's workspace, with
fixed UUIDs (00001_baseline.sql). Every collective gets exactly those two rows,
forever, owned by whoever happens to be the seed partner. They are not platform
machinery like the Concierge (ADR-0094) — they are **examples**: the first thing
a new partner should see in their own workspace, ready to poke at and make their
own.

Dogfooding (2026-06-07): a partner created after the seed gets nothing — the demo
agents belong to Kai, not them. The demo agents should be seeded once at partner creation, editable and hideable by the partner.

Two distinct things are wanted: a **canonical template** the collective curates
over time, and a **partner-owned copy** every new partner receives — taken at the
moment they join, and theirs from then on.

## Decision

### 1. Canonical templates live at collective scope

The template set (proposed: tell-me-a-joke, tell-me-a-secret) is stored as
**collective-owned agents** (ADR-0094) flagged as templates — proposed
`is_template BOOLEAN NOT NULL DEFAULT false` on `agents`. A template is a real
collective agent row with a flag; it is editable by a collective admin
(ADR-0094's `agent:manage_collective` gate, the ADR-0091 pattern) and changes
over time. It is **not** itself invocable as a partner's agent — it is the
mould, not a cast.

### 2. Copy-on-create

The partner-creation flow copies the **current** template set into the new
partner's workspace as partner-owned agents. The hook is precise:
`ProvisionPartner` (tools/provision-partner/store.go) already inserts the
partners row + workspace + `workspace.owner` grant in **one transaction** — the
copy is one more step in that same transaction. For each template:

- INSERT an `agents` row, `owner_scope='partner'`, `owner_partner` = the new
  partner, `workspace_id` = their fresh workspace, copying name / description /
  classification / system_prompt / response_field from the template **as it
  stands right now**.
- Copy the template's ACLs (so the demo's open/denied posture carries).

The copy carries no link back to the template — once cast, it is the partner's
own agent, indistinguishable from one they built.

### 3. The partner can edit or HIDE their copy — never lose it

The copy is an ordinary partner-owned agent: full CRUD under the partner's
existing `agent:edit`/`agent:delete` gates (ADR-0015). A partner who doesn't
want the demo can **hide** it — proposed `hidden_at TIMESTAMPTZ` on `agents`, a
soft mark that drops the agent from the partner's own listings and the
collective discover/listing surfaces, **without** deleting it. Hide ≠ delete:
the standing product rule is that a user never loses the ability to create or
edit; hiding is reversible, and the row (and its history) survives. Delete stays
available too — hide is the gentler default, not a replacement.

### 4. Copy-on-create ONLY — no sync

When a collective admin later edits a template, **existing** partner copies are
untouched. New partners get the newer template; everyone who already has a copy
keeps theirs. This is deliberate: a partner's copy is *theirs*, and silently
rewriting an agent a partner may have edited (or come to rely on) would be the
opposite of ownership. There is no fan-out, no version pointer, no migration on
template edit. New template versions are never synced into copies.

### 5. Backfill for partners that already exist

> **Proposal (open question):** copy-on-create only fires for partners created
> *after* this ships, leaving the existing cast (Kai, Noor, Sam, Priya, Marcus,
> Jo, …) without their own copies. Two ways to close that gap, proposed:
> 1. **One-time backfill** in the implementing migration — for every existing
>    partner with a workspace and no copy of a template, insert one now (idempotent,
>    keyed so re-running is a no-op, exactly like the seed migrations' ON CONFLICT
>    discipline). This makes the running fixtures match what a fresh partner gets.
> 2. **An admin "seed templates to this partner" action** — a button on the
>    admin Agents tab (ADR-0094) that runs the same copy for a chosen partner on
>    demand, for partners who joined before the feature or who deleted their copies
>    and want them back.
>
> The proposed default is **both**: the one-time backfill so the seeded cast is
> consistent immediately, and the admin action as the durable escape hatch
> (re-seed after a delete; seed a partner who predates the feature). Confirm at
> implementation whether the admin action is in scope for the first slice or a
> named follow-up.

## Consequences

- A new partner lands with example agents in *their own* workspace — the
  onboarding moment the demo agents were always meant to be, now actually theirs.
- The collective can improve the examples over time and new partners benefit,
  with zero risk to anyone's existing agent (no sync, by decision).
- Hide is the model for "I don't want this" without ever breaking the keep-CRUD
  rule — a soft mark, reversible, deletion still available beside it.
- The copy is taken inside the existing provision transaction, so a copy failure
  rolls the whole partner-create back (the tool already rolls back the Keycloak
  user on a DB failure) — no half-provisioned partner.
- The template/copy split means "delete the template" and "delete my copy" are
  unrelated acts: removing a template stops *future* partners getting it and
  changes nothing for anyone who already has one.
- The backfill question is the only thing standing between "fresh DBs are
  perfect" and "the existing cast matches" — proposed answer above; it is a
  one-migration decision, not an architectural one.
