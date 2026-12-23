# ADR-0143: Release Announcement Pipeline

**Status:** Accepted  
**Date:** 2026-06-30

## Context

Before this ADR, tags triggered a build-push-deploy pipeline but produced no
GitHub Release and no user-visible change log. Partners had no way to know
what changed between the version they last used and the version running today.

## Decision

We add a release announcement pipeline in four slices, all shipping together:

### S1 — Announcement forums

Two new flags on `forums`:

- `is_announcement` — discussions in this forum surface in the login-time
  "new since last visit" banner.
- `discussions_restricted` — only the forum owner or a collective admin can
  open new threads; replies are open to all members. Prevents the announcement
  forum from becoming a general chat channel.

A new partner preference `release_announcement_last_seen` (RFC 3339 timestamp)
is stamped whenever a partner visits an announcement forum or dismisses the
banner. `checkAnnouncements` runs during session hydration: it fetches the
partner's announcement forums from the gateway, compares `latest_discussion_at`
against the preference, and sets `HasNewAnnouncements` on the session — gating
the banner that appears at the top of every page until the partner visits.

### S2 — MOTD forum per collective

Each collective has exactly one system announcement forum, designated by a new
nullable column `collectives.motd_forum_id`. `NULL` means no MOTD forum
configured; the collective is silently skipped during fan-out.

`provision-partner` converge provisions the MOTD forum automatically as step 4
of `convergeCollective` via `EnsureMOTDForum` — idempotent, runs on every
deploy. It:

1. Checks whether `motd_forum_id` is already set; if so, returns immediately.
2. Inserts a forum (`slug='announcements'`, `is_announcement=true`,
   `discussions_restricted=true`).
3. Grants `channel.owner` on the forum to the collective's first admin partner.
4. Stamps `collectives.motd_forum_id` with the new forum's ID — all in one
   transaction.

This means operators never create announcement forums by hand and CI never
needs to know which forums exist.

### S3 — GitHub Release automation

A new `announce` job in `.github/workflows/release.yml` runs in parallel with
the `deploy` job after images are built. It calls `tools/announce-release.sh`,
which:

1. **Determines the comparison range** — previous stable tag for stable
   releases, previous tag of any kind for pre-releases. If no prior tag exists,
   caps at 100 commits.

2. **Parses conventional commits** in the range into three sections:
   - `Breaking Changes` — `type!:` or `type(scope)!:` subjects
   - `What's New` — `feat:` / `feat(scope):` subjects
   - `Fixes` — `fix:` / `fix(scope):` subjects
   - `chore:`, `docs:`, `refactor:`, `style:`, `test:`, `build:`, `ci:` are
     silently skipped (too noisy for a user-facing change log)

3. **Creates a GitHub Release** (idempotent — skips if it already exists) with
   a Full diff link for developers. Marked `--prerelease` for `-rc.*` /
   `-beta.*` / `-alpha.*` tags.

4. **Posts to collective MOTD forums** — see S4. Skipped for pre-release tags.

### S4 — Gateway fan-out

Rather than CI knowing the collective topology (slugs, Keycloak URLs, forum
UUIDs), the gateway exposes a single internal endpoint:

```
POST /v1/internal/release-announce
Authorization: Bearer <RELEASE_ANNOUNCE_TOKEN>
Content-Type: application/json

{"tag": "v0.5.26", "body": "## What's New\n..."}
```

The endpoint:
- Returns **404** when `RELEASE_ANNOUNCE_TOKEN` is unset — indistinguishable
  from a missing route, following the same disabled-by-404 pattern as
  `GET /version` (ADR-0141).
- Authenticates with constant-time bearer comparison.
- Calls `MOTDTargets` — queries all collectives with `motd_forum_id IS NOT NULL`,
  resolves the first `collective.admin` partner per collective as the thread
  author.
- Posts a discussion to each target forum using the existing `OpenThread` path.
- Returns `{"posted": N, "skipped": M}`.

CI sends one request with two env vars (`ANNOUNCE_GATEWAY_URL` +
`ANNOUNCE_TOKEN`). The gateway handles N collectives transparently — adding a
new collective to the platform automatically includes it in future announcements
once `provision-partner` has run.

The forum body strips the Full diff link before posting: the announcement is a
summary for Partners, not a developer diff.

## Authentication design

The endpoint uses a static pre-shared bearer token (`RELEASE_ANNOUNCE_TOKEN`
on the gateway, `ANNOUNCE_TOKEN` as the GitHub Actions secret). Both must hold
the same value, set out-of-band:

- Gateway: `aws ssm put-parameter /collective/prod/RELEASE_ANNOUNCE_TOKEN` →
  `fetch-secrets.sh` writes it to `/etc/collective/env` → gateway picks it up
  on next deploy.
- GitHub Actions: repository secret `ANNOUNCE_TOKEN` + repository variable
  `ANNOUNCE_GATEWAY_URL`.

No Keycloak bot account, no per-collective credentials. The token grants access
only to this one endpoint.

## Consequences

**Good:**
- Every stable release automatically gets a GitHub Release with a meaningful
  change log.
- Partners see a "new announcements" banner on their next login after any
  release.
- Adding a new collective requires no CI configuration — `provision-partner`
  converge wires it up on the next deploy.
- Two secrets total, regardless of how many collectives the installation runs.
- The pipeline is fully gated — missing secrets skip that leg gracefully; the
  pipeline never goes red over an announcement failure.
- The announce job runs in parallel with deploy; a slow deploy does not delay
  the GitHub Release creation.

**Trade-offs:**
- Conventional commit discipline is required in PR titles for the change log to
  be useful. Commits that don't start with `feat:`, `fix:`, or a `!` variant
  are silently omitted. Enforced by convention, not CI lint.
- `BREAKING CHANGE:` git trailer footers are not parsed — only the `type!:`
  subject-line convention is detected. Acceptable because all breaking changes
  in this project use the subject-line form.
- The MOTD forum thread is authored as the collective's first admin partner
  (resolved at fan-out time), not a dedicated bot account. This is correct
  — the admin owns the forum anyway — but it means the thread appears to come
  from that person.
