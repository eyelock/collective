# Tests

Three layers, increasing in cost and fidelity:

| Layer | Where | What it tests | Speed |
|---|---|---|---|
| **Unit** | `services/*/main_test.go`, `services/*/access_test.go`, etc. | Pure logic in isolation. No DB, no network. | ~0.5s per service |
| **E2E (tutorials)** | `tests/e2e/[0-9][0-9]-*.sh` | Tutorial-style walkthroughs against the running stack. Asserts every "Expected" block from `docs/tutorial/`. | ~10s end-to-end |
| **CI** | `.github/workflows/tests.yml` | Both layers, on every push and PR. | ~3 min cold start |

## Layers in detail

### Unit (Go + vitest)

Boring stdlib testing. Lives next to source:

```bash
make test                       # all per-service unit tests
cd services/registry && go test ./... -v -run TestDecideAccess
```

The pure-logic-test pattern is established in [`services/registry/access.go`](../services/registry/access.go) + [`access_test.go`](../services/registry/access_test.go) — `decideAccess` is a pure function that takes ACL rows and decides allow/deny. Easy to add cases. New services follow the same shape: extract the pure logic into its own file, test it alongside.

### E2E (bash + tutorials)

`tests/e2e/` carries one executable script per tutorial in `docs/tutorial/`. Each script `source`s [`lib.sh`](./e2e/lib.sh) and uses `step`, `pass`, `fail`, `assert_eq`, `acquire_token`, `psql_exec`, …

```bash
make test-e2e                   # full suite (4 scripts, 47 assertions)
make test-e2e-02                # single tutorial by number
make test-reset                 # truncate transient state for a clean baseline
```

Test IDs (T2.10 etc.) match section anchors in the tutorial docs — a failed ID points at a single line of human-readable documentation. See [`docs/feature-reference/manual-test-plan.md`](../docs/feature-reference/manual-test-plan.md) for the full index.

### CI

GitHub Actions runs unit + e2e against Postgres + Keycloak (via docker-compose) on every push. Failed runs upload `tests/e2e/last-run.json` and per-service logs as artifacts.

## Sensor surface

After any E2E run, `tests/e2e/last-run.json` carries a structured summary:

```json
{
  "schema_version": 1,
  "started_at": "2026-05-19T19:13:07Z",
  "ended_at":   "2026-05-19T19:13:16Z",
  "ok": true,
  "totals":     { "pass": 47, "fail": 0, "skip": 0 },
  "failed_ids": [],
  "scripts":    [ { "name": "01-first-interaction", "pass": 15, "fail": 0, … } ]
}
```

This is the file a [YNH sensor](https://eyelock.github.io/ynh/#/sensors) can watch when an agent is changing the codebase. Recipe:

```toml
# in a YNH harness for working on Collective:
[[sensors]]
name    = "collective-tests"
type    = "file"
path    = "tests/e2e/last-run.json"
```

…or run-on-demand:

```toml
[[sensors]]
name    = "collective-tests"
type    = "command"
command = "cd /path/to/collective && make test-e2e >/dev/null 2>&1; cat tests/e2e/last-run.json"
interval = "5m"
```

The agent loop driver reads the JSON between turns; the single boolean `ok` field is the at-a-glance signal, `failed_ids` says exactly what broke, and `scripts[*].name` points at which tutorial to open.

## Adding a new test

**New tutorial + E2E pair:**

1. Write `docs/tutorial/NN-some-workflow.md` with numbered "TN.x" sections, each with an `Expected:` block
2. Write `tests/e2e/NN-some-workflow.sh` that `source`s `lib.sh` and asserts each `TN.x`
3. Add the test IDs to `docs/tutorial/manual-test-plan.md`
4. Add a `test-e2e-NN` target to the `Makefile` if you want a one-button rerun

`run-all.sh` picks up any `[0-9][0-9]-*.sh` automatically.

**New unit test:**

1. Add `*_test.go` (Go) or `*.test.ts` (TypeScript) next to source
2. Keep the pure logic extractable — if your test needs a DB or HTTP server, you're testing at the wrong layer; write an E2E script instead

## Hygiene

- `tests/e2e/.runs/` and `tests/e2e/last-run.json` are gitignored — transient
- Always run `make test-reset` between manual experiments and `make test-e2e` so the deltas land deterministically
- Test scripts use `set -uo pipefail` — they fail loud, fast, and on undefined vars
