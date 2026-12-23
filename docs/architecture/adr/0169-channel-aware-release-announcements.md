# ADR-0169 — Channel-aware release announcements

**Status:** Proposed
**Implementation:** Built alongside this ADR (issue #489) — migration, gateway fan-out filter, provisioning reconcile, release-pipeline gateway selection
**Date:** 2026-07-06
**Builds on:** ADR-0163 (three-layer box: prod/edge release channels, each with its own gateway + database), ADR-0142 (the release-announce endpoint and its MOTD fan-out)

---

## Context

ADR-0163 split the box into two channels — `prod` (stable releases, `c1`+)
and `edge` (RC candidates, `c0`) — each running its own gateway process
against its own database (`collective_prod` / `collective_edge`). The
release pipeline's forum-announce step predates that split and still
assumes a single box:

- `tools/announce-release.sh` posts to one `ANNOUNCE_GATEWAY_URL`, with no
  notion of which channel it's hitting.
- The gateway's `POST /v1/internal/release-announce` handler
  (`services/gateway/handlers_announce.go`) fans out to *every* collective
  with `motd_forum_id` set, on the assumption that every collective on the
  box runs the version just released.
- Pre-releases post nothing, on either channel.

That assumption breaks in two ways once a box is running the split:

1. A stable release announced to the prod gateway is correct for `c1`+,
   but if `ANNOUNCE_GATEWAY_URL` is misconfigured (or a future restore
   process leaves a channel ambiguous), there's nothing structural
   stopping a wrong-channel post.
2. A single-DB-backup restore would
   land a legacy copy of `collectives` into whichever channel's DB it
   restores into — including a stale `c0` row inside `collective_prod`,
   complete with its old `motd_forum_id`. The prod gateway's fan-out would
   post to that stale forum, which no real `c0` user reads (they're on the
   edge DB) — a silent, wrong announcement with no code path stopping it.

## Decision

### 1. `collectives.channel` — a reconciled-on-deploy column, not a one-time migration value

Add a nullable `channel` column (`'prod' | 'edge' | NULL`) to `collectives`.
It is **not** backfilled by the migration — instead it is reconciled every
time `tools/provision-partner`'s converge loop runs, exactly the way
`hostname` already is (`UpsertCollective`, `COALESCE(EXCLUDED.channel,
collectives.channel)`): this box's own `COLLECTIVE_CHANNEL` env value is
authoritative for every collective its manifest touches, but an empty
value never nulls out an existing one.

This makes the guard self-healing regardless of when or whether a future
`restore-transform.sh` (S5/Phase-D, not yet built) explicitly cleans up
stale rows: the *next* converge run on each box stamps the correct channel
onto the collectives it actually owns. A row a restore leaves behind in
the wrong DB simply never gets touched by that box's converge (it isn't in
that box's manifest) and keeps a `channel` value that won't match — which
is exactly what the fan-out filter below needs.

### 2. The gateway fans out by its own channel, not blindly

`services/gateway` reads `COLLECTIVE_CHANNEL` at startup (`srv.channel`,
mirroring the existing `releaseAnnounceToken`/`goldSweepToken` env-read
pattern). `MOTDTargets` gains a `channel` parameter: empty string means
"unrestricted" (today's behavior, for non-split single-box installs);
non-empty means "only collectives whose own `channel` column matches."
A stale or `NULL`-channel row is silently excluded — no special-casing of
"is this restored data," just an equality check that happens to be false
for anything not converged onto this box.

This is deliberately a **defense-in-depth backstop**, not a replacement
for getting the restore step right. When S5's restore-transform script
exists, it should still actively suspend or clear a moved collective's
row in the DB it no longer belongs to — but even if that step is
imperfect or skipped, this filter means a stale row can't cause a
mis-announcement.

### 3. Release pipeline picks the gateway by release kind

`tools/announce-release.sh` keeps `ANNOUNCE_GATEWAY_URL`/`ANNOUNCE_TOKEN`
as the prod-channel pair (unchanged names — avoids touching whatever's
already configured in repo vars/secrets) and adds an optional edge pair:
`ANNOUNCE_GATEWAY_URL_EDGE`/`ANNOUNCE_TOKEN_EDGE`. A stable release posts
via the prod pair; a pre-release posts via the edge pair, prefixed with a
one-line banner noting it's a pre-release live on the demo channel only.
Either pair being unconfigured skips that release kind's post — so RCs
stay silent (today's behavior) until the edge pair is set up.

## Consequences

- **A stale cross-channel `collectives` row can no longer cause a
  wrong-channel forum post** — the fan-out query excludes it by
  construction, independent of whether any cleanup step ever runs against
  it.
- **Non-split, single-box installs are unaffected.** `COLLECTIVE_CHANNEL`
  unset → `s.channel == ""` → `MOTDTargets` applies no filter, same
  behavior as before this ADR.
- **RCs can now announce**, once the edge gateway pair is configured —
  previously they were silent unconditionally.
- **Still open:** true cutover safety also needs the S5 restore-transform
  step to exist and to set (or clear) `channel` sensibly during a DB
  restore. This ADR's schema guard reduces the blast radius of that step
  being late, wrong, or skipped — it does not make the restore step
  itself unnecessary.

## Open questions

1. Should `restore-transform.sh` (when built) actively `UPDATE
   collectives SET channel = NULL` (or delete/suspend) for any
   collective moving off a box's DB, as an explicit signal, rather than
   relying solely on the next converge run to overwrite it? Leaning yes —
   explicit is better than "eventually consistent" for a one-shot cutover
   step.
2. Multi-channel-per-collective is not a case this ADR handles (a
   collective belongs to exactly one channel at a time) — if that ever
   changes, the column becomes a set, not a scalar.
