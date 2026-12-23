# ADR-0056: Data-processing consent management (FR75)

**Status:** Accepted
**Implementation:** Implemented — recording (consent_preferences, registry endpoints, web /consent). Enforcement of the `analytics` basis landed (FR75 follow-on): the meter's per-agent analytics surface (`/v1/analytics/agents`, ADR-0040) excludes agents whose owner has opted out; billing reads (`/v1/usage`, `/v1/distribution`) are unaffected because they run under the mandatory `service_delivery` basis. `training`-basis enforcement remains deferred — no training pipeline exists yet. Verified in the 2026-06 compliance closeout (fresh-partner walk + e2e 37): the discoverable web surface is the profile **Data & Privacy** tab (user-menu entry), which now also shows the read-only mandatory-processing panel; the standalone `/consent` page remains as the deep-link surface.
**Date:** 2026-05-26
**Supersedes:** —
**Superseded by:** —

## Context

FR75 is one of three compliance requirements that must land before the EU AI Act becomes fully applicable in August 2026. Partners must be able to:

1. See what data the platform holds about them.
2. Understand on what legal basis that data is processed.
3. Manage their preferences for the processing activities that are not strictly necessary to operate the service.

The platform already holds interaction history, usage aggregates, and contractor profiles. Before this decision, none of this was surfaced to the Partner, and there was no way to opt out of analytics or training data use.

## Decision

### 1. Three processing bases, one mandatory

The platform recognises three categories of data processing:

| Basis | Legal ground | Opt-out? |
|---|---|---|
| `service_delivery` | GDPR Art. 6(1)(b) — contractual necessity | No — implied by account existence |
| `analytics` | GDPR Art. 6(1)(a) — consent | Yes |
| `training` | EU AI Act Art. 10 — explicit opt-out right for AI training data | Yes |

`service_delivery` is never stored in the table — it is hardcoded as always-granted in the response shape. Only the two opt-out-able bases are rows in `consent_preferences`.

### 2. Schema

```sql
CREATE TABLE consent_preferences (
  id               UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  partner_id       UUID         NOT NULL REFERENCES partners(id) ON DELETE CASCADE,
  collective_id    UUID         NOT NULL REFERENCES collectives(id),
  processing_basis TEXT         NOT NULL CHECK (processing_basis IN ('analytics', 'training')),
  granted          BOOLEAN      NOT NULL DEFAULT true,
  recorded_at      TIMESTAMPTZ  NOT NULL DEFAULT now(),
  UNIQUE (partner_id, processing_basis)
);
```

Absence of a row means the default applies (granted=true, opt-in). A Partner who has never changed anything has no rows. Upsert semantics keep the table minimal.

### 3. API surface (registry)

Two endpoints, self-service only (caller must be the same partner as the path username):

- **`GET /v1/partners/{username}/consent`** — returns the full consent status: data inventory (interaction count, earliest interaction, has_profile, has_usage_aggregates), all three processing bases with current grant state, and last_updated timestamp.
- **`PUT /v1/partners/{username}/consent`** — accepts `{"preferences": [{"basis": "analytics", "granted": false}]}`. Validates bases; rejects `service_delivery` (not opt-out-able). Upserts each preference.

### 4. Web surface

`GET /consent` and `POST /consent` — a self-contained page showing the data inventory, a read-only mandatory-processing panel, and a form for the two opt-out-able bases. No separate admin view.

### 5. No outbox events for consent changes

Consent preference changes do not flow through the outbox. The `recorded_at` timestamp on each row is the audit trail for the individual record. If an outbox-based audit trail for consent changes is needed later (e.g., for DSAR export), that is a follow-on ADR.

## Alternatives considered

- **Single `consented_at / revoked_at` columns on the `partners` table.** Too coarse — cannot represent per-basis preferences or future additional bases.
- **Storing `service_delivery` in the table.** Rejected — it is not user-configurable and adding it would imply it could be revoked, which is misleading.
- **Outbox events on every preference change.** Deferred — not required for the August 2026 compliance window; `recorded_at` is sufficient for now.

## Consequences

- Partners have a visible, self-service consent surface — the EU AI Act and GDPR requirements for transparency and opt-out are met.
- `analytics` and `training` opt-out are stored; the meter and any training pipeline must respect these flags.
- FR76 (deletion request flow) will build on this same partner-centric, self-service pattern.

## References

- FR74 (agent withdrawal), FR75 (this ADR), FR76 (deletion request)
- ADR-0015 (RBAC permission slugs), ADR-0031 (trust posture — registry authenticates forwarded JWT)
- EU AI Act Article 10, GDPR Article 6(1)(a)(b)
