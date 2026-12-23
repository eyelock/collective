# 0091 — Collective-owned instances bind admin-only

- Status: Accepted
- Implementation: Implemented — `integration:manage` now gates binding a collective-owned instance (both lender-rule sites: forum/discussion bindings and task bindings) and listing `/v1/collective-integrations`; web forum picker offers collective instances only to collective admins
- Date: 2026-06-06
- Amends: ADR-0086 (the lender rule's collective arm), ADR-0087 (task bindings inherit the same arm)

## Context

ADR-0086's lender rule had two arms: a **partner-owned** instance binds only when
the caller owns both the instance and the forum; a **collective-owned** instance
could be attached by *anyone allowed to manage the target* — which includes every
forum owner on their own forum.

Under that rule Noor — a plain Partner, not a collective admin — could open the
binding picker on his own forum and be offered the collective-owned Slack
instances. Binding never exposes the token, but it
*spends* the collective's credential: it points the admin-configured Slack app
at a channel of the member's choosing, with no admin in the loop. The owner of
the credential (the collective, acting through its admins) had no say in where
it gets used.

The product decision: a collective-owned instance is bound **by a collective
admin only** — on any forum. The collective instance remains the path for
members who can't (or shouldn't) configure external systems themselves, but the
hookup is an admin act, exactly like registering the instance was.

## Decision

Binding a collective-owned instance requires **`integration:manage`** at
collective scope — the same permission that creates, tests, and deletes the
instance. Checked through the registry (ADR-0015/0037), never local role SQL.

- **Forum/discussion bindings** (gateway `handleCreateForumBinding`): the
  collective arm of the lender rule now calls `requireIntegrationManage`.
  Owning the forum is necessary-but-not-sufficient context — the earlier
  `channel:manage` gate still runs; the instance check is additional.
- **Task bindings** (gateway `handleCreateTaskBinding`): same arm, same check,
  on top of the ADR-0087 ticket-write gate.
- **`GET /v1/collective-integrations`** is now `integration:manage`-gated too:
  with binding admin-only, nobody else has a use for the list (it never carried
  credentials).
- **Web**: the forum binding picker merges collective instances only for
  collective admins (`IsCollectiveAdmin` display hint; the gateway enforces).
  A non-admin owner sees only their own instances.

The partner arm is unchanged: own instance + own forum.

## Consequences

- A member's forum can still ride the collective's Slack app — but a collective
  admin connects it. Self-serve hookup of collective credentials is gone, by
  choice: every use of a collective credential is an admin decision.
- The picker stays honest ("pick one of your integrations" is now literally
  true for non-admins).
- Admins on another member's forum see only collective instances (unchanged);
  non-admin owners see only their own.
- E2E: ch33 33K updated — the member-readable list assertion flips to 403, and
  a new step proves owning the forum is not enough for a collective instance.
- If self-serve demand returns, the escape hatch is an approval flow
  (member requests, admin approves) — a new ADR, not a quiet regression of
  this one.
