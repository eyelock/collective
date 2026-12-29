# 0097 — Unified integrations API + edit-in-place

- Status: Accepted
- Implementation: Implemented — `/v1/integrations` (GET/POST/PATCH/DELETE/{id}/test/{id}/containers) replaces both legacy families; per-row guard in the gateway; Edit disclosure on both integrations surfaces; e2e ch33 §K/§L extended
- Date: 2026-06-07
- Amends: ADR-0070 (partner credential API shape), ADR-0086 (completes the unification at the API layer), ADR-0091 (list gating becomes row omission), ADR-0092 (the shared surface gains the Edit affordance)

## Context

ADR-0086 unified the storage: every integration instance is one row in the
`integrations` table with an `owner_scope`. The API never caught up — two
parallel families survived (`/v1/partner-integrations`,
`/v1/collective-integrations`), each carrying its own authorization style
derived from the URL rather than the data. Building edit-in-place (the
dogfooding ask: rename an instance, rotate a token, without delete-and-recreate
breaking every binding) would have meant entrenching the split with two new
PATCH routes.

Two latent defects made the case sharper:

- The collective-scope container browse was **dead on develop**: the web picker
  proxied to `GET /v1/integrations/{adapter}/containers`, a route dropped in the
  0086/0091 cut — a silent 404 degrading the picker to manual entry.
- `docs/protocol/api.md` still described the pre-0091 access rules.

With the v0.5.0 API freeze on the deferred-list, this never gets cheaper than
now (consolidate foundations, don't iterate on them).

## Decision

**One resource family. Authorization derives from the LOADED ROW's
`owner_scope`, never from the URL.**

```
GET    /v1/integrations                 caller's partner rows always; collective
                                        rows only for integration:manage holders
                                        (omitted, not an error — ADR-0091's gate
                                        becomes row omission in the one list)
POST   /v1/integrations                 body carries owner_scope (partner default;
                                        collective ⇒ integration:manage)
PATCH  /v1/integrations/{id}            edit display_name / credentials
DELETE /v1/integrations/{id}
POST   /v1/integrations/{id}/test       live ListContainers probe, both scopes
GET    /v1/integrations/{id}/containers per-instance browse (fixes the dead
                                        collective picker; collective rows
                                        browsable by any member — they back the
                                        binding pickers)
```

The per-row write guard (`integrationRowGuard`): load the row →
`owner_scope=partner` ⇒ caller must own it (a foreign row and a missing row are
the same silent 404, indistinguishable); `owner_scope=collective` ⇒
`integration:manage` via the registry (ADR-0015/0037/0091).

**PATCH semantics.** Editable: `display_name` + credential fields.
`adapter_type` is immutable — a different system is a different instance;
Remove covers that. The instance id never changes, so bindings survive by
construction. Credential merge: secrets are write-only (the form can't
round-trip them), so submitted non-empty fields OVERWRITE and blank fields KEEP
stored values — decrypt the stored set, overlay, re-encrypt under the row's own
key; a partial credential set is never stored. A change to an address field needs
the secrets used with that address in the same request, so a blank secret keeps the
stored value only while the address stays the same. Slack connection-field changes
re-run `auth.test` (same enrichment as create). `inbound_ready` recomputes from
the existing list projection; Test validates edited creds — no new machinery.

**Non-secret prefill + secret presence.** The list projection gains `config`:
a strict whitelist (`org`, `api_base`, `endpoint_url`, `bucket`, `region`,
`prefix`) so the edit form can prefill — never any token/secret/key value. It
also gains `creds_present`: the NAMES of credential keys holding a value
(presence only), so the edit form marks saved write-only secrets as
"saved · leave blank to keep it" — an empty password input otherwise reads as
"nothing configured" and sends the owner hunting for tokens they already saved
(dogfood 2026-06-07).

**One secret does not outlive a move.** An edit that points a GitHub or JIRA
integration at another server clears its `webhook_secret` unless it brings a
different one ([ADR-0135](0135-external-identity-resolution.md)).

**Web.** Each row on the shared integrations surface (ADR-0092 — Workspace
settings and the admin console alike) gains an Edit disclosure, reusing the
add form's per-adapter field set (`integration_cred_fields`, extracted shared —
no fork); secrets render blank with a "leave blank to keep the current value"
hint. One web Test handler serves both pages. The two container proxies
collapse to `GET /integrations/{id}/containers`; the dead adapter-keyed picker
script is deleted.

## Consequences

- The old families are **removed**, not aliased (0.x remove-don't-retire): nine
  gateway routes become six; `handlers_partner_integrations.go` is gone; every
  caller (web handlers, e2e ch33/ch47, `docs/protocol/api.md`, this tutorial)
  moved in the same change — pre-API-freeze, so no external clients existed.
- `GET` semantics change vs ADR-0091's letter: a non-admin listing no longer
  sees a 403 on the collective family — collective rows are simply absent from
  the one list. The gate is the same; only its surface form changed. The
  permission read is best-effort: a registry failure omits collective rows
  rather than failing the caller's own list.
- Store seam: `IntegrationHead` (row identity for the guard + lender rule)
  replaces `PartnerIntegrationOwner`; `DeleteIntegration` +
  `UpdateIntegration` replace the per-scope deletes. The lender rule's call
  sites (ADR-0086/0087/0091) are unchanged in behaviour.
- Creates return **201** for both scopes (the collective family returned 200).
