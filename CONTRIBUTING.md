# Contributing to Collective

Issues, discussions and pull requests are welcome. Please read the
[Code of Conduct](CODE_OF_CONDUCT.md), and report security problems privately as described in
[SECURITY.md](SECURITY.md), never in a public issue.

## Proposing a change

1. Open an issue (or a discussion, for an idea or a question) before a large change, so the shape
   can be agreed first. Check the [ADR index](docs/architecture/adr/INDEX.md): much of what looks
   arbitrary is a recorded decision. Issue and pull request numbers in docs, ADRs and code
   comments that date from before this repository was public refer to an earlier tracker: they do
   not resolve here, and the same number may now belong to something else.
2. Fork the repository and branch off `develop` (see [Branching & commits](#branching--commits)).
3. Run `make check` locally, then open a pull request **into `develop`** and fill in the template.
4. CI must report **All Clear**, and every review conversation must be resolved, before it merges.
   See [`.github/BRANCH_PROTECTION.md`](.github/BRANCH_PROTECTION.md).

## First read

- [docs/runbooks/dev/dev-setup.md](docs/runbooks/dev/dev-setup.md) — one-time local setup, `make dev`, DB migrations
- [docs/runbooks/lifecycle/secrets-setup.md](docs/runbooks/lifecycle/secrets-setup.md) — all env vars, their roles, and bring-up order for non-dev deployments
- [docs/runbooks/lifecycle/provision.md](docs/runbooks/lifecycle/provision.md) — cloud provisioning: bootstrap the state bucket, then `tofu apply` the box (AWS)
- [docs/runbooks/change/deploy-and-rollback.md](docs/runbooks/change/deploy-and-rollback.md) — releasing a tag, rollback, SSH deploy config
- [docs/runbooks/operator-roles.md](docs/runbooks/operator-roles.md) — who can do what to an installation (bootstrap / release / support), which role a task needs, and where each stops ([ADR-0125](docs/architecture/adr/0125-operator-capabilities-bootstrap-release-support.md))
- [docs/architecture/adr/INDEX.md](docs/architecture/adr/INDEX.md) — architecture decision index

## Tech stack

Collective is a small fleet of Go services around one Postgres, with an HTMX web
tier and a single TypeScript service. There is **no build pipeline** for the
front end and **no ORM** for the back end — both are deliberate.

### Service topology

| Service | Port | Language | Responsibility |
|---|---|---|---|
| `web` | 7500 | Go + HTMX | The browser UI. Renders server-side `html/template`, proxies to the gateway/registry. |
| `gateway` | 7100 | Go | Public API. Interaction dispatch, **LLM provider calls**, metering, skill injection, eval engine + **River** job runner. |
| `registry` | 7101 | Go | Identity, RBAC, agents/skills/plugins, the workspace **git bundle** endpoint. |
| `concierge` | 7200 | **TypeScript** | The conversational MCP orchestration loop — the one place a streaming agent loop is idiomatic. |
| `meter` | 7300 | Go | Usage rollup + true-cost metering. |
| `notifier` | 7400 | Go | Notification delivery via credential-bound channel adapters. |
| `logger` | — | Go | Outbox → ledger drainer (no HTTP server). |
| `mock-runtime` | 7600 | Go | A fake partner runtime for tests. |
| Postgres | 5432 | — | The single datastore — **and** the outbox **and** the job queue. |
| Keycloak | 8080 | — | OIDC issuer; one realm per collective. |

### Choices

- **Go, no ORM.** Services use [`pgx`](https://github.com/jackc/pgx) directly —
  hand-written SQL, no query builder. Access is **fail-closed**: a lookup error
  or missing row denies, it never falls through to a permissive default.
- **Postgres is the spine.** It is the datastore, the **transactional outbox**
  (every side effect is a row the `logger`/`notifier` drain), and the
  **job queue** — [River](https://riverqueue.com) (`river_job` tables) runs
  background work (e.g. Silver eval runs, ADR-0140) on the same `pgxpool`, no
  Redis. Its schema is applied by `migrate up` as a dedicated step.
- **HTMX + [Basecoat](https://basecoatui.com), no build pipeline.** The web tier
  ships server-rendered `html/template` with HTMX for partial swaps and Basecoat
  for styling. There is no bundler, no JS framework — template JS is hand-written
  and inline. (`html/template` files are out of prettier's scope.)
- **TypeScript only in `concierge`.** Everything else is Go; the conversational
  loop is the one place a TS agent runtime earns its keep.
- **Keycloak** issues every member token; the gateway also mints collective-signed
  JWTs (ADR-0071) verified via its JWKS.

### Key patterns

- **Outbox, not direct side effects.** Emit a row (`InsertOutbox`); a drainer
  delivers it. This is how `llm.usage`, notifications, and channel posts flow.
- **The `_store.go` seam.** Handlers depend on small interfaces; the `pgx*Store`
  implementation lives in `*_store.go`. SQL there is covered by E2E (ADR-0036)
  and excluded from unit diff-coverage, so handler logic stays unit-testable with
  fakes on both sides.
- **RBAC by slug.** Permission checks pass a capability slug (e.g. `plugin:read`)
  to the registry's decision endpoint — never inline SQL on permission tables.
- **Collective-scoped queries.** Tenant rows are always filtered by
  `collective_id`; a query that forgets it is a tenancy bug.
- **Live-derived state, not denormalised flags.** Values that can change (a
  skill's grade, a runtime mode, a threshold) are read fresh from their source on
  each request rather than cached in a column that can rot.

## Branching & commits

The repo uses Gitflow. Branch off `develop`, squash-merge back via PR.

```
develop → fix/my-fix
develop → feat/my-feature
develop → chore/my-chore
```

Commit messages follow Conventional Commits (`feat:`, `fix:`, `chore:`, `docs:`, `refactor:`).

### Sign-off (DCO)

Collective is licensed under the [Apache License, Version 2.0](LICENSE). By
contributing, you certify the [Developer Certificate of Origin](https://developercertificate.org/)
(DCO) 1.1: that you wrote the change or otherwise have the right to submit it under that licence.
Show this by signing off **every commit**:

```
git commit -s -m "feat: add the thing"
```

This adds a `Signed-off-by: Your Name <you@example.com>` trailer, using your `user.name` and
`user.email` from git config. Use your real name. To fix a commit you forgot to sign, run
`git commit --amend -s` (or `git rebase --signoff develop` for several), then force-push your own
branch. A pull request whose commits are not all signed off cannot be merged.

The DCO check is skipped on a release pull request, one into `main` from this repository's `develop`
or `release/*` branch: every commit in it was checked when it entered `develop`, and its range includes
commits from before sign-off was required. Every other pull request has its commits checked, including
a `hotfix/*` pull request into `main`, because its commits never went through `develop`.

## Releases

Versioning is git-tag-only (no VERSION file). **Never** open `develop → main` directly, create
releases by hand, or tag off any branch but `main`:

1. Cut `release/vX.Y.Z` from `develop`, push, open a PR to `main`.
2. If the release branch is BEHIND `main` (a hotfix landed since), merge `origin/main` into it so the
   release PR merges cleanly.
3. Merge with a **true merge** (`gh pr merge --merge`, not squash).
4. On `main`: `make check`, then an annotated tag (`git tag -a vX.Y.Z`), push the tag.
5. **Mandatory back-merge**: PR the release branch into `develop`, then delete it.

## Quality gate

Formatting and lint are **enforced in CI** (the `format + lint` job, which **All Clear** — the
check the branch rulesets require — depends on) and locally by a pre-commit hook. Install the hook once per checkout:

```bash
make hooks          # pre-commit runs `make fmt-check`
```

Day-to-day:

```bash
make fmt            # format the whole repo — Go (goimports + gofmt -s), TS/CSS (prettier)
make fmt-check      # no-write check — exactly what CI and the hook run
make lint           # golangci-lint (Go) + tsc --noEmit (TypeScript)
make test           # per-service unit tests
make check          # fmt-check + lint + test — local rehearsal of the CI gates
```

Notes:

- **Go formatting** is `goimports` (import grouping, `-local github.com/eyelock/collective`)
  then `gofmt -s`. **Go lint** is golangci-lint (config in `.golangci.yml`) — fix violations at
  the source, never with `//nolint`.
- **Go `html/template` files and markdown are out of prettier's scope** (no robust Go-template
  formatter) — see `.prettierignore`. They stay hand-maintained.
- Run `make fmt` before you commit. If CI's `format + lint` gate is red, you skipped a step.

### What CI runs when

| Trigger | What runs |
|---|---|
| Draft pull request | Guard checks and unit tests; no format + lint, E2E or coverage |
| Ready pull request into another branch (a stack slice) | Guard checks, unit tests, format + lint |
| Ready pull request into `develop` or `main` | All of the above, plus E2E and coverage |
| `run-e2e` label on any pull request, draft or not | The full E2E suite (`e2e-nightly.yml`) |
| Nightly, 03:17 UTC, or a manual dispatch | The full E2E suite (`e2e-nightly.yml`) |

Changes that touch no code skip unit tests, E2E and coverage. The `run-e2e` run
is separate from **All Clear**, so check its own result. The design is
[ADR-0176](docs/architecture/adr/0176-two-tier-ci-fast-lane-for-stacked-prs.md).

## The harness's remote includes are pinned

`.agents/harness/plugin.json` pins every remote include to a full commit SHA
(`ref`). ynh refuses a harness folder whose includes it cannot fetch and verify,
so on a fresh machine or a CI runner accept the pinned ones in the same step:

```bash
ynh check . --trust
```

`ynh image` applies the same rule. To take a newer version of an include, change
its `ref` in a pull request.

## The sensor baseline

`.ynh/baseline/` is **tracked**, and that is deliberate.

The ynh harness (`.agents/harness/plugin.json`) declares sensors — `lint`,
`coverage`, `suppressions`, and so on — that `ynh check` runs and gates on.
Gating on exit code alone is unwinnable on a repository that is not already
clean, and a gate nobody can satisfy is a gate everybody disables. So the
baseline records a fingerprint per output line of a failing sensor: a failure
whose fingerprints are all recorded is pre-existing and does not block, and
only *new* lines do.

```bash
ynh check local/collective-dev                  # the gate
ynh check local/collective-dev --calibrate      # prove the sensors still observe
```

It reads back as three counts a flat threshold cannot give you — **new**
(blocks), **known** (forgiven), and **fixed** (debt paid, so the ratchet
tightens itself). The `suppressions` sensor uses `ratchet: count` instead,
because a second `//nolint` beside an existing one changes no fingerprint;
there, the total is the finding. Note the recorded `total` counts output
*lines*, which for that sensor is the directives plus its one summary line.

**`--update-baseline` is a deliberate act, not routine hygiene.** It records
debt as accepted. ynh refuses to run it inside an agent session or in CI for
exactly that reason — nothing being gated may rewrite the gate's own reference
point. Run it locally, read what it is about to forgive, and commit the result
with a note saying why.

```bash
ynh check local/collective-dev --update-baseline --only <sensor>
```

**Resolve a baseline conflict by inspection, never by reflex.** Every natural
resolution *widens the amnesty*: a union keeps both sides' forgiveness, `-X
ours` keeps one branch's wholesale, and regenerating accepts whatever happens
to be failing right now. The files are one per sensor precisely so that two
branches touching different sensors never collide — when they do collide, work
out which findings are genuinely pre-existing on the merged tree and record
those.

A tracked baseline is also what makes a fresh clone reproduce the same verdict
as the machine that recorded it. One that lives only in a developer's working
copy forgives different debt for every developer and gates nothing in CI.

## Service-addressing convention (ADR-0155)

Every service has up to three env-var roles. They collapse to the same `localhost:<port>` value
in dev — zero config required for `make dev`.

| Role | Pattern | Used for |
|---|---|---|
| Bind port | `<SERVICE>_PORT` | `ListenAndServe` |
| Peer URL | `<SERVICE>_URL` | Service-to-service calls on the internal mesh |
| Public URL | `<SERVICE>_PUBLIC_URL` | Addresses embedded in things that leave the system: JWKS issuer, webhook URLs, notification links, git-bundle URLs, MCP adapter endpoints |

**Gateway-issuer constraint:** `GATEWAY_PUBLIC_URL` is the `iss` claim in every collective-signed
JWT. Partner runtimes verify tokens by fetching `{GATEWAY_PUBLIC_URL}/v1/.well-known/jwks.json`.
In production this must be the URL that external verifiers can reach — never a private mesh address.

**Dev tunnels (inbound-webhook testing):** `make dev-tunnel` — or
`COLLECTIVE_TUNNEL=1|<your-reserved-ngrok-domain> make dev` — starts an ngrok tunnel to the
gateway (an already-running one is detected and reused). The URL feeds the **web pane's**
`GATEWAY_PUBLIC_URL` only, where it is display-only (copy-ready webhook URLs + the Slack app
manifest). Never set `GATEWAY_PUBLIC_URL` on the gateway pane in dev: per the issuer constraint
above it becomes the `iss` claim, and the registry then rejects every member token.

**MCP adapters** (`mcp-stdio`, `collective-mcp`) prefer `CONCIERGE_PUBLIC_URL` /
`METER_PUBLIC_URL` and fall back to `CONCIERGE_URL` / `METER_URL` for backward compat.
This lets the internal mesh address and the public MCP endpoint differ without breaking existing
single-host deployments.

When adding a new service that external clients reach, follow the same pattern: add `*_URL` for
peer calls and `*_PUBLIC_URL` for the externally-embedded address, both defaulting to
`http://localhost:<port>`.

## List-pagination convention (ADR-0139)

Every endpoint that returns a **collection** paginates with one standard. The body stays a
**bare array** (rows unchanged, no envelope); the "next page" is advertised in an RFC 8288
`Link` header — **presence of `rel="next"` is the only "has more" signal** (no `has_more`
field). The `next` URL is opaque, so an endpoint may use offset or keyset internally and switch
later without a contract change.

| Part | Shape | Rule |
|---|---|---|
| Page | `?limit=N` (default 50, max 100) + opaque `?after=<cursor>` | `Link: <…&after=…>; rel="next"` when more rows exist |
| Sort | `?sort=-field` (JSON:API syntax) | Allowlisted fields, each index-backed, **always** an `id` tiebreaker |
| Filter | named params per endpoint | Allowlisted → known columns; `collective_id` always server-enforced (ADR-0014) |

Use the shared `libs/svcclient` helpers — **never** hand-roll: the single-page read surfaces the
`Link` header (web BFF stamps `next` onto an HTMX "Load more"; CLI follows on demand); **`ListAll`**
auto-follows `rel="next"` to exhaustion. Any internal/background consumer that needs every row
(reconciliation, sweeps, aggregation) **must** call `ListAll`, or it silently caps at page one.

Keyset for append-only/high-churn lists (interactions, inbox, tickets, usage, audit, …); offset is
fine for small, bounded, randomly-addressed lists. Domain-bounded lists (an agent's ACLs, a
workspace's tokens) need only a defensive cap until they demonstrate growth. A cursor is valid only
for the `(sort, filter)` it was issued under.

**Totals** are an opt-in `X-Total-Count` response header (GitLab convention), never a body field and
never on the `Link` header. Emit it only where a UI needs "X of N" **and** the `COUNT(*)` is cheap
(bounded/offset lists). **Don't** emit it on keyset firehoses or large sets — that's the cost keyset
avoids; use "Load more" / "50+" there instead. See ADR-0139 §8.

When adding a list endpoint, follow this; don't invent a per-endpoint shape.

### Web UI consumption pattern

The API contract above is necessary but not sufficient — several `web` handlers still fetch a
collection to exhaustion (`ListAll` or a hand-rolled `for next := svcclient.NextLink(...)` loop)
and render every row on one page. That's the right call for an internal/background consumer
(reconciliation, a CSV export) but wrong for a browser page: it's slow at scale and defeats the
whole point of the API being paginated. **One canonical pattern, don't invent a per-page shape**:

- **Fetch one page, not the exhausted list.** Call the single-page read (`s.gatewayGetArray`/
  `s.registryGetArray`, or the first page of a manual loop), not `ListAll`, in the handler that
  renders a browser page.
- **The nav shape follows the endpoint's own shape — two patterns, picked per endpoint, not per
  page:**
  - **Keyset firehoses (no `X-Total-Count`)** — a live/append-only set has no stable "page N of M"
    (a keyset cursor can't jump backward to an arbitrary page without re-walking from the start, and
    the set changes under you anyway). These get **"Load more"**: surface `NextURL` on the page
    struct from `svcclient.NextLink(hdr)` plus whatever query params the page's own filters need
    preserved, and one `{{if .NextURL}}<a href="{{.NextURL}}" class="btn-sm-outline">Load more
    <noun> →</a>{{end}}` (see `handleNotifications`/`templates/notifications.html` — the reference
    implementation for this shape). This is a genuine infinite-scroll idiom — each click should
    **append** rows to what's already rendered, not replace the page's contents; a plain full-page
    "Load more" link that only ever shows the latest page (no accumulation, no way back) is neither
    a pager nor infinite scroll and must not be used.
  - **Bounded/offset lists that emit `X-Total-Count`** (small, randomly-addressable — e.g.
    `/v1/admin/members`) — a real "page N of M" exists and is cheap to compute
    (`ceil(total/limit)`), so these get a **numbered pager**, and it's a shared, reusable widget —
    don't hand-roll a page's own: call `buildPager(r, basePath, total)` (`services/web/pager.go`) for
    the Go side and render it with `{{template "pager" .YourPagerField}}`
    (`templates/partials/pager.html`). Windowed (first/last page + a small run around the current
    page, `…` gaps between) so the control stays a fixed, small size no matter how large the
    collection grows — never render one button per page. See `.agents/skills/collective-ux/SKILL.md`'s
    "Pagination" section and `handleAdmin`'s Members tab (`services/web/handlers_admin.go`) for the
    reference usage.
  - Don't mix the two on one endpoint, and don't invent a third shape — every list is one or the
    other by whether it emits `X-Total-Count`.
- **Filter/summary counts under pagination are capped, not computed over an exhausted fetch.**
  If a page shows counts derived from the list (e.g. a chip's badge count, a "X of Y" summary),
  compute them from the **one page actually fetched**, and when that page's response carries a
  `next` `Link` (more rows exist beyond what you counted), render the count as `"N+"` rather than
  a precise number that quietly excludes rows you never fetched. This mirrors the already-shipped
  `unseenCount` badge convention (`services/web/handlers_other.go`, `unseenBadgeCap`) — reuse that
  shape, don't invent a second one. Only use an exact count when the endpoint emits
  `X-Total-Count` for that exact query (rare — see the totals rule above).
- **A page merging multiple collections (e.g. a directory combining members + agents) needs every
  merged source to support real pagination before the page can too.** Partial support (one source
  paginated, one not) can't be cleanly merged into one cursor — don't half-wire it; either both
  sources paginate or the page stays a defensive-cap render until they do.

## Adding an ADR

Every non-trivial architectural decision gets an ADR. ADRs are immutable once accepted —
supersede rather than edit. The next free number is always `max(existing numbers) + 1`.

```
docs/architecture/adr/<NNNN>-<kebab-title>.md
```

At minimum: **Context**, **Decision**, **Consequences**.

## Tutorials are first-class deliverables

Every capability that ships needs its tutorial chapter in the same PR (`tests/e2e/NN-*.sh` +
`docs/tutorial/`). A PR that adds a feature without a tutorial is incomplete.

## Schema changes

Use goose migrations — never edit the baseline (`tools/migrate/migrations/00001_baseline.sql`):

```bash
make migrate-create NAME=add_my_column
```

See ADR-0053 for the migration model.
