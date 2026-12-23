# ADR-0185: Price-book sync from the open LiteLLM price map — proposed, confirmed, never auto-applied

**Status:** Proposed
**Implementation:** Not started — design-only
**Date:** 2026-07-21
**Builds on:** ADR-0117 (effective-dated `llm_price_book`, insert-only repricing — the invariant this automates *around*, not away), ADR-0119 (the `(vendor, model)` catalogue keying), ADR-0149/0150/0151 (retirement, platform-model-admin gate, platform default), ADR-0164 (audit trail every applied change lands in)
**Relates:** ADR-0183 (source of the price map, but no proxy deployment required — the map is a public artefact), the `collective-llm-models` skill (whose manual repricing chore this mostly retires)

---

## Context

`llm_price_book` is maintained by hand: a human notices a vendor repriced or shipped a model, loads the `collective-llm-models` skill, and writes a migration inserting a new effective-dated row. The discipline is right (historical usage is never re-priced; every rate change is an insert with `effective_from`), but the *noticing* is unreliable — a stale rate silently mis-prices every call until someone catches it, and cost accuracy is the foundation ADR-0118 distribution and ADR-0184 caps both stand on. ADR-0183's reconciliation signal will *detect* staleness after the fact; this ADR shortens the window by catching it at the source.

LiteLLM maintains, as a plain public JSON artefact independent of its proxy ([`model_prices_and_context_window.json`](https://github.com/BerriAI/litellm/blob/main/model_prices_and_context_window.json)), a community-updated map of per-token pricing (input/output/cache-read/cache-write), context windows, and capability flags for essentially every commercial model. It is the de-facto open price map, and it is exactly the shape our price book eats — but it is community-maintained, occasionally wrong, and occasionally lags a vendor announcement. A price error written into our book corrupts cost accuracy for real money; therefore the map can *propose* but must never *decide*.

## Decision

**A sync job diffs the upstream price map against the catalogue's current effective rates and produces a proposed changeset. A platform model admin confirms; confirmation inserts effective-dated rows through the existing audited mutation path. Nothing is ever auto-applied, and models are never auto-added.**

### 1. Scope: rates for models we already carry — nothing else

The sync considers only `(vendor, model)` pairs already present in `llm_models` (including retired ones — their historical accuracy still matters for late-arriving usage). It never creates catalogue rows: adding a model remains a deliberate act (ADR-0150 gate, `collective-llm-models` skill) because the model id must exactly match the vendor API and that judgment stays human. Map entries for models we don't carry are ignored; catalogue models *absent* from the map are reported as "unpriced upstream" (informational — our book remains authoritative).

Matching reuses the ADR-0117 base-alias-prefix rule in reverse: an upstream dated entry (`claude-haiku-4-5-20251001`) matches our undated base the same way the logger's pricing query does, preferring exact, then longest base. One rule, both directions, already tested.

### 2. The diff, and its unit discipline

For each matched model the job converts upstream per-token USD to our per-mtok columns (input / output / cache-write / cache-read) and compares against the current effective `llm_price_book` row. Divergence beyond a relative tolerance (default 0.5% — absorbs float noise, surfaces real repricing) yields a **proposed row**: full four-bucket rate, `effective_from` = confirmation date, plus provenance (map commit hash / fetch date and the upstream values pre-conversion, so the reviewer checks the conversion, not just the conclusion). Non-USD entries are skipped loudly (`currency` discipline per ADR-0117). Missing buckets upstream (some models carry no cache pricing) propose NULL-equivalent zero-rates only when the vendor genuinely has no such bucket — otherwise the bucket is flagged "upstream incomplete" and the proposal requires manual entry for that field rather than guessing.

The fetch is **pinned**: the job reads the map at a recorded upstream commit, and the fetched artefact is stored with the proposal. A re-run against the same commit is a no-op (idempotent by content hash) — determinism first, freshness second.

### 3. Confirmation path: the existing gate, the existing audit

Proposals surface on the platform model admin surface (`llm_config.go` family, ADR-0150 gate) as a reviewable changeset — per model: current rate, proposed rate, delta %, provenance. Confirming applies the inserts through the same audited mutation path as every other catalogue action (`auditModelAction`, ADR-0164); rejecting records the rejection so the same upstream delta isn't re-proposed on every run. There is no bulk-blind-accept: the reviewable unit is the changeset, but the reviewer sees every row.

The insert-only invariant is untouched by construction — the job's only write capability is "insert new effective-dated row via the gated endpoint." It cannot mutate or delete a historical rate; nothing about ADR-0117's re-pricing discipline changes.

### 4. Cadence and drift alerting

- **On demand:** a make target / admin action ("check for pricing drift now") — the day a vendor announces new pricing, the answer is one click, not one migration.
- **Scheduled:** a periodic run (weekly default) that emits a notification (ADR-0122 rails) *only* when the diff is non-empty — "pricing drift detected for N models, review at <path>". Quiet when the world is quiet.
- **New-model nudge (informational only):** upstream entries for enabled vendors that match no catalogue row are listed in the drift report as "available upstream, not carried" — a scouting report for the human who owns catalogue additions, never an auto-add.

## Slices

- **S1 — Fetch + diff + report:** pinned fetch, unit conversion, tolerance diff, drift report (CLI/admin read surface). No writes — immediately useful as a manual audit tool.
- **S2 — Confirm-apply:** proposal persistence, admin review surface, gated audited insert, rejection memory.
- **S3 — Schedule + notification:** periodic run and the non-empty-diff alert.

## Rejected alternatives

- **Auto-apply on drift:** a silent billing-input change driven by an unaudited community file. Cost accuracy is the one place "human confirms" is non-negotiable — the whole design exists to get automation's coverage with none of its authority.
- **Runtime lookup of the upstream map** (price calls off the live JSON, no local book): makes billing depend on a third-party artefact's availability and content at dispatch time, destroys the effective-dated history that repricing discipline requires, and un-pins determinism. The book remains the only thing the logger reads.
- **Auto-adding models from the map:** model ids must match the vendor API exactly and carry catalogue judgment (defaults, tool-support flags, retirement posture); a wrong auto-added id silently breaks dispatch (per the `collective-llm-models` skill's own warning).
- **Scraping vendor pricing pages directly:** N fragile scrapers vs one maintained community artefact that already normalizes the buckets we need; the confirm gate covers the trust gap either way.

## Consequences

The repricing chore becomes: read a diff, click confirm — with provenance attached and the audit trail unchanged. The manual path stays available (migrations still work; the skill still applies for additions/retirements). One new fetch job, one proposal table, one admin review surface, one scheduled notification. Dependency on the upstream map is read-only, pinned, and advisory — if it vanished tomorrow, we're back to exactly today's manual process, no worse.
