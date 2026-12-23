# 0180 — Credentials as a spine capability: `kind` + `enabled_spines`

- Status: Proposed
- Implementation: In progress — S1 (this slice) adds `kind`/`enabled_spines` to `integrations` and the gateway read model; the Spines UI and `adapter_type` retirement land in later slices (see issue #754)
- Date: 2026-07-17
- Builds on: ADR-0066 (adapter framework), ADR-0070 (partner integration credentials), ADR-0086 (unified `integrations` table), ADR-0079 (Store spine), ADR-0162 (Schedule spine), ADR-0072/0073 (Discuss/Tasks/Store spine naming)
- Related: issue #754 (Spines pages — separate Credentials from spine bindings)

## Context

A credential today is registered per `adapter_type`: connecting one GitHub token
to back a Discuss channel, a Tasks tracker, and a Store repo requires
registering it three times, as `github-discussions`, `github-issues`, and
`github-repo` — three separate `integrations` rows, three separate secrets in
the vault, no link between them even though they're the same token.

This also means "which spines can this credential back" has no data-driven
answer — it's inferred from the adapter-type string, independently, in at
least nine call sites across the gateway and web layers (`validAdapters`,
`isScheduleCalendarAdapter`, `listContainersForAdapter`, `isLLMVendor`,
`inboundSecretKey`, and four web-side picker filters). A fine-grained GitHub
token frequently does NOT carry every grant its adapter type implies — it may
have Discuss and Store access but not Tasks — and today's model has no way to
record that; the row's mere existence is read as "this token can do
everything github-issues/discussions/repo can do."

We're separating credential *storage* from spine *bindings* in the UI (a new
Spines page: a Credentials tab, plus one tab per spine — Discuss, Tasks,
Store, Schedule). That UI needs a data model where one credential can serve
multiple spines, and where a partner can tell the platform exactly which
grants a token actually carries.

## Decision

Add two columns to the existing `integrations` table (no new table, no
rename — the composite FKs from five referencing tables and the encryption
model are undisturbed):

- **`kind`** — the external system the credential authenticates to:
  `slack`, `github`, `jira`, `s3`, `email`, `ical`, `caldav`, `anthropic`,
  `openai`. The three GitHub adapter types collapse onto one kind; everything
  else is 1:1 with today's `adapter_type`.
- **`enabled_spines`** — a `text[]` naming which of `discuss`/`tasks`/`store`/
  `schedule` this specific row's grants may back. This is **user-narrowable**,
  not derived: `spinesForKind[kind]` is the ceiling (what the kind can ever
  back), `enabled_spines` is the subset actually granted. A Slack credential's
  ceiling and its enabled set are always the same (`{discuss}` — nothing to
  narrow); a GitHub credential's ceiling is `{discuss, tasks, store}` and the
  owner picks which of those three this particular token actually has.

`adapter_type` is **not removed in this slice**. It remains the source of
truth for the nine existing call sites (inbound webhook secret resolution,
container-list dispatch, schedule poll `source` strings, LLM key resolution)
until they're individually switched to `(kind, spine)` dispatch in a later
slice. Every row created through the legacy create/patch path gets `kind` and
`enabled_spines` computed automatically (`kindForAdapterType`,
`defaultSpinesForAdapterType`) so existing callers are unaffected and every
row's capability set exactly matches what it was created for — no row is
silently widened by the migration.

## Consequences

- One credential can now legitimately back more than one spine, once the
  Credentials UI creates rows with `kind='github'` directly (existing
  per-adapter-type rows are NOT merged automatically — a partner who wants
  the one-credential-many-spines shape creates a new row and rebinds).
- `spinesForKind` becomes the one authoritative ceiling map — the web layer
  reads it from the API's list/create responses rather than re-deriving its
  own adapter-type allowlists (fixing the nine-places-duplicated problem this
  ADR set out to name).
- A follow-up ADR/slice retires `adapter_type` once every reader is on
  `(kind, enabled_spines)` — that migration must dedupe display names for any
  partner who still holds multiple legacy github-* rows under the same name,
  since collapsing to `kind` narrows the uniqueness key.
- No change to encryption, key selection, or any FK — this is additive.
