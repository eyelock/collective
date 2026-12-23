# ADR-0175: Collective-level settings store, and a migration plan for the settings sprawl

**Status:** Proposed
**Implementation:** Not started.
**Date:** 2026-07-12
**Builds on:** ADR-0080 (partner-preferences store — the pattern this generalises to collective scope, and the alternatives-considered analysis this reuses), ADR-0119 (multi-vendor LLM defaults — one of the table families folded in here), ADR-0140 (skill evals — another), ADR-0150 (platform model admin — source of the "don't build a primitive for one consumer" discipline applied to platform scope here)
**Superseded by:** —

## Context

Deciding where a partner-invite TTL should live shows that there is no
generic per-collective settings store. The two answers considered
in the moment (a new dedicated table; a bolted-on `collectives` column) were
both defensible in isolation, but bolting columns onto `collectives` is
already the established reflex for "one collective-wide knob": five separate
migrations have each added one single-purpose column to that table
(`public_profile_enabled`, `public_tagline`, `live_poll_seconds`,
`motd_forum_id`, `channel`), none thematically related to any other, each its
own migration.

Alongside that, five narrow tables have accreted that all share one shape —
one row per collective or per partner, a couple of typed config columns, plus
`updated_at`/`updated_by` boilerplate repeated in every migration:

| Table | Migration | Config columns | Domain |
|---|---|---|---|
| `collective_llm_defaults` | `20260620111515_llm_models_and_provider_selection.sql` | `default_vendor`, `default_model` | LLM resolution (ADR-0119) |
| `partner_llm_defaults` | `20260622074417_partner_llm_defaults.sql` | `default_vendor`, `default_model` | LLM resolution (ADR-0119) |
| `collective_eval_settings` | `20260630090100_eval_settings.sql` | `silver_pass_threshold`, `min_case_count` | Skill evals (ADR-0140 §7) |
| `partner_eval_settings` | `20260630090100_eval_settings.sql` | `silver_pass_threshold` | Skill evals (ADR-0140 §7) |
| `cost_distribution_policy` | `00001_baseline.sql`, extended `20260623054042_cost_distribution_true_cost.sql` | `method`, `markup_multiplier`, `collective_key_markup`, `partner_key_markup`, `concierge_cost_allocation` | Billing (ADR-0118) |

None of these six locations (the five `collectives` columns plus these five
tables — `cost_distribution_policy` predates a naming convention, hence the
`_policy` suffix instead of `_settings`) is individually unmanageable. The
concern is the trend: every new collective-wide or partner-wide knob reaches
for either a fresh `ALTER TABLE collectives` or a fresh single-purpose table,
each with its own migration, its own store file, its own boilerplate. At
~20 total config values today this is still legible; it will not stay legible
at 40.

This codebase has already solved the equivalent problem once. ADR-0080 built
`partner_preferences` — a one-row-per-key JSONB table, gated by a code-level
key allowlist — specifically to stop "new preference = new migration" at the
partner-UI-state layer, and its alternatives-considered section already
rejected both a single blob column and typed-columns-per-preference for the
reasons that apply here too. This ADR generalises that pattern one scope up.

### Two tables, not one: `preferences` vs `settings` are different access models

`partner_preferences` (ADR-0080) is **self-only/sovereign** — modelled on the
consent store (ADR-0056): a partner reads and writes only their own row, no
admin override, because it holds personal UI/session state that follows the
person. That access model does not fit collective-level config. A collective's
invite TTL, live-poll interval, or LLM default is **admin-set and
member-readable** — a collective admin (gated by the existing
`integration:manage` permission, the same one that already gates
`SetCollectiveLLMDefault`) writes it, and any authenticated member of that
collective can read it. This is the same distinction `platform_model_admins`
draws between "admin who manages" and "member who consumes."

So the new store is named and shaped for that access model explicitly, and is
**not** called `collective_preferences` — "preference" in this codebase
already means self-only sovereign state; reusing the word for admin-set
tenant-wide config would blur a distinction the naming currently makes for
free. It is called `collective_settings`, matching the existing
`collective_eval_settings`/`schedule_settings` naming convention.

### Do we need `platform_preferences` / `platform_settings` too?

No — not yet. There is exactly one platform-wide (cross-collective) config
value in the schema today: `llm_models.is_platform_default` (ADR-0151), a
boolean column with a partial unique index, deliberately *not* built as a
generic store because a platform default must point at one specific
currently-enabled catalogue row, not a free-text pair. `platform_model_admins`
(ADR-0150) is an access-grant list, not a KV settings store, and that ADR's
own "Costs/deferred" section states the applicable discipline directly:
*"resist reflexively adding another single-purpose table... revisit the real
primitive once there's a second concrete consumer, not before."* One
consumer does not justify a new generic store. This ADR takes no action at
platform scope; if a second genuinely platform-wide, admin-set, freely-typed
config value shows up, build `platform_settings` then, using the same shape
this ADR establishes for `collective_settings`.

## Decision

### 1. Schema — a per-collective namespaced KV, shaped exactly like ADR-0080's

```sql
CREATE TABLE collective_settings (
  collective_id UUID        NOT NULL REFERENCES collectives(id) ON DELETE CASCADE,
  key           TEXT        NOT NULL,
  value         JSONB       NOT NULL,
  updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_by    TEXT        NOT NULL,
  UNIQUE (collective_id, key)
);
```

`updated_by` is present (unlike `partner_preferences`, which omits it) because
every existing settings-shaped table in the sprawl this replaces
(`collective_llm_defaults`, `collective_eval_settings`,
`cost_distribution_policy`) already carries it, and an admin-set,
member-visible value is exactly the kind of change where "who changed this"
matters — self-only preferences never needed that audit surface because only
the owner could ever have written it.

### 2. Gateway API — read open to members, write gated by `integration:manage`

```
GET /v1/collectives/{slug}/settings              → {"settings": {<key>: <value>, …}}
PUT /v1/collectives/{slug}/settings               ← {"settings": {<key>: <value>, …}}  (upsert one or more)
```

`GET` requires only membership in the collective (any role) — settings are
tenant-visible by design (e.g. a member needs to see the live-poll interval or
the invite TTL). `PUT` requires `integration:manage`, the same permission that
already gates `SetCollectiveLLMDefault` and `SetCollectiveEvalSettings` —
reusing the existing collective-admin permission rather than inventing a new
one. A batch write validates every key against the allowlist before writing
any of them (no partial writes), same as ADR-0080 §3.

### 3. A registered key allowlist — the same discipline as `prefSpecs`

A `collectiveSettingSpecs` map in the gateway is the allowlist; each entry
carries a value-shape validator. Adding a setting is one line; no migration,
no new column, no new endpoint. Unknown keys reject with 400.

### 4. Migration plan for the existing sprawl

Not a single flag-day cutover — each source migrates independently, in its
own PR, when its owning area is next touched, so this ADR does not become a
big-bang rewrite blocking unrelated work. The mapping:

| Existing location | New key | Notes |
|---|---|---|
| `collectives.public_profile_enabled` | `profile.public_enabled` | Column dropped once migrated |
| `collectives.public_tagline` | `profile.tagline` | Column dropped once migrated |
| `collectives.live_poll_seconds` | `discussions.live_poll_seconds` | Keep the 2–60s bound as an allowlist validator, replacing the column `CHECK` |
| `collectives.motd_forum_id` | `discussions.motd_forum_id` | Value is a forum UUID; validator checks it parses as UUID (existing FK-level integrity is not reproducible in JSONB — see Consequences) |
| `collectives.channel` | *(not migrated)* | Infra/deploy metadata (ADR-0163 release channel), not tenant config — stays a column, queried by deploy tooling, not app settings surfaces |
| `collectives.seeded_at` | *(not migrated)* | Operational idempotency marker, not a setting |
| `collective_llm_defaults` (table) | `llm.default_vendor` / `llm.default_model` | Table dropped once migrated; existing `(vendor, model)` free-text-pair semantics carry over unchanged into two JSONB string values (or one object — implementer's call) |
| `collective_eval_settings` (table) | `evals.silver_pass_threshold` / `evals.min_case_count` | Table dropped once migrated |
| `cost_distribution_policy` (table) | `billing.distribution_method`, `billing.markup_multiplier`, `billing.collective_key_markup`, `billing.partner_key_markup`, `billing.concierge_cost_allocation` | Table dropped once migrated; this is the largest single migration (5 keys) — do it last, after the pattern has proven itself on smaller cases |

`partner_llm_defaults` and `partner_eval_settings` are **out of scope for this
ADR** — they're partner-scoped, not collective-scoped, and belong in
`partner_preferences` territory conceptually, except they share
`collective_settings`'s admin-adjacent access model (an eval threshold a
partner sets for their own agent isn't sovereign personal state either). If a
`partner_settings` table is wanted for symmetry, that's a follow-up ADR, not
bundled here.

**Not migrated, kept as their own tables — deliberately:**

- `schedule_settings` — FK-joined with `availability_windows`/`bookings`,
  `confirmation_mode` gated by a `CHECK` constraint tied to booking lifecycle.
  Moving it to JSONB loses a real database guarantee for no benefit; it's
  already minimal (2 config columns).
- `concierge_settings` — joined with `contractor_profiles` in a single query
  for system-prompt fallback; already minimal (2 config columns).
- `integrations.config` JSONB — correctly heterogeneous-by-design already
  (adapter-specific credential/config bags); not a KV settings store, no
  change.

### 5. `partner_invite_ttl_hours` lands in `collective_settings` from day one

The first consumer: `invites.ttl_hours` in `collective_settings`,
not a new `collectives` column. It proves the
pattern before the backfill migrations in §4 happen.

## Alternatives considered

Same three alternatives ADR-0080 considered, re-evaluated at collective scope
— outcome unchanged:

- **A single JSONB blob column on `collectives`.** Rejected for the same
  concurrent-write-clobber reason as ADR-0080 §Alternatives — an admin editing
  the invite TTL and a background job updating the live-poll interval in the
  same request window would race on a read-modify-write of the whole blob.
  One row per key keeps every write an independent upsert.
- **Continue bolting typed columns onto `collectives`.** Rejected: this is
  the status quo being fixed. Five migrations for five unrelated columns is
  the sprawl signal that prompted this ADR.
- **One shared `entity_preferences` table keyed by `(entity_type, entity_id,
  key)` covering both partner and collective scope.** Considered, rejected:
  the access models genuinely differ (self-only vs. admin-write/member-read),
  and encoding that distinction as a runtime check on a shared table is worse
  than encoding it as two tables with two different permission gates. The
  schema shape is deliberately duplicated, not shared, because the
  *behavior* isn't shared.
- **`platform_settings` in the same ADR.** Rejected per the Context section
  above — no second consumer exists yet; building it now would be exactly
  the reflexive single-purpose-table pattern ADR-0150 warned against, just
  inverted (a premature generic store instead of a premature narrow one).

## Consequences

**Positive**
- Adding a new collective-wide setting becomes a one-line allowlist entry,
  not a migration — matching what ADR-0080 already achieved at partner scope.
- Stops the `ALTER TABLE collectives ADD COLUMN` reflex; five unrelated
  single-purpose columns is the last time that pattern runs unchecked.
- Five narrow tables (`collective_llm_defaults`, `partner_llm_defaults`,
  `collective_eval_settings`, `partner_eval_settings`, `cost_distribution_policy`)
  collapse toward one store plus one sibling, each migrated independently and
  reversibly.

**Costs / deferred**
- **Loses FK/CHECK-level integrity for the migrated values.** `motd_forum_id`
  currently benefits from being an actual FK-able column in some validation
  paths; as a JSONB value it's validated only at the allowlist layer, not the
  database layer. Same tradeoff ADR-0080 already accepted for
  `partner_preferences`, now extended to collective scope — acceptable
  because these are narrow, allowlist-validated values, not accepted for
  `schedule_settings`/`concierge_settings` which is why those stay separate
  tables (§4).
- **Six migrations to fully realize §4**, each a data-backfill + drop-column/
  drop-table, done independently over time rather than as one PR. Until each
  one lands, both the old location and the new key may transiently coexist —
  each migrating PR's job is to cut over reads/writes atomically and drop the
  old source in the same PR, not leave both live.
- `partner_llm_defaults`/`partner_eval_settings` remain unaddressed pending a
  possible future `partner_settings` ADR — noted, not solved here.
