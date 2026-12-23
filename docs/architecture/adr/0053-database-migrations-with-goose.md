# ADR-0053: Database migrations with goose

**Status:** Accepted
**Implementation:** Implemented — `tools/migrate` (goose-as-a-library CLI, embedded migrations); `migrations/00001_baseline.sql` (full schema snapshot); `make dev-infra` runs `migrate up`; `migrate up` step added to the e2e suite (`run-all.sh`) and CI (`ci.yml`); the postgres `init.sql` mount removed from `docker-compose.yml`.
**Date:** 2026-05-26
**Supersedes:** —
**Superseded by:** —

## Context

Until now the entire schema lived in a single ~1000-line `infra/docker/postgres-init.sql`, mounted into the postgres container at `/docker-entrypoint-initdb.d/init.sql`. The postgres image **only runs that script on an empty data volume**. So any schema change — a new table, a new CHECK value, a new seed row — could not be applied to a running database. The only way to pick up a change was `docker compose down -v` (nuke the volume) and re-provision from scratch, throwing away all local data. Several ADRs already carried the scar tissue of this: ADR-0045 notes "a schema change requires a fresh DB locally", ADR-0040 notes the usage projection's key change "requires a fresh DB (this init script)".

This is recreate-the-world pain. It also means there is no forward-only history of how the schema evolved, no rollback, and no path to data migrations (backfills, transforms) that aren't expressible as idempotent `CREATE ... IF NOT EXISTS`.

The services already use `jackc/pgx/v5` (pgxpool) and read `DATABASE_URL`. We want a migration tool that speaks the same database, ships with the repo, and runs on the host (services run on the host in dev, not in compose).

## Decision

**1. Adopt [goose](https://github.com/pressly/goose) as the migration engine, used as a library — not shelled out.** A dedicated module `tools/migrate` (own `go.mod`, matching the `tools/diffcov` convention) wraps goose's `RunContext` behind a thin CLI: `up`, `down`, `status`, `create <name> sql`, `version`. Clear non-zero exit on error.

**2. Migrations are embedded via `embed.FS`.** `//go:embed migrations/*.sql` bakes the SQL into the binary, so `migrate up` works from any working directory and in CI without the source tree laid out a particular way. `goose.SetBaseFS(embeddedMigrations)` + `goose.SetDialect("postgres")`. `create` is the one exception — it writes a new file to the on-disk `migrations/` dir (goose's generator can't write into an embed FS).

**3. goose needs a `database/sql` handle; the services use pgxpool.** We bridge with pgx's stdlib driver: `sql.Open("pgx", dsn)` with `_ "github.com/jackc/pgx/v5/stdlib"` imported. Same `DATABASE_URL`, same default DSN (`postgres://collective:dev@localhost:5432/collective?sslmode=disable`).

**4. A single `00001_baseline` snapshot, not a reconstructed per-feature history.** The cut-over migration is the *entire current schema* lifted verbatim from the former `postgres-init.sql`. We deliberately did **not** retro-fit one migration per past feature — that history is fiction and the squash-merged commit log already records it. Future changes are new, forward-only migrations on top of the baseline.

**5. Timestamp versioning (goose's default) for new migrations.** `create` produces `YYYYMMDDhhmmss_name.sql`. This avoids the merge-collision pain sequential integers cause when parallel branches each grab "the next number" (the recurring ADR#/e2e#/tutorial# collisions in this repo). The baseline is the one hand-numbered file (`00001`) so it always sorts first.

**6. The baseline stays idempotent, so existing databases converge.** Every object in the baseline keeps its `CREATE ... IF NOT EXISTS` / `INSERT ... ON CONFLICT DO NOTHING` guards. Running `migrate up` against an already-provisioned database is a no-op that simply records version `00001` in goose's `goose_db_version` table. Fresh databases get the full schema; existing ones just get the version row. Either way the DB ends up tracked.

**7. goose statement annotations.** goose splits plain DDL on semicolons. Five seed statements contain a semicolon *inside* a string literal or an inline comment (`INSERT INTO agents`, `INSERT INTO permissions`, `INSERT INTO project_deliverables`, and — folded in when this branch merged develop's forums work — `INSERT INTO forums` and `INSERT INTO discussion_members`); those are wrapped in `-- +goose StatementBegin` / `-- +goose StatementEnd` so goose treats each as one statement. There are no `CREATE FUNCTION` bodies, `DO $$` blocks, or triggers in the schema, so nothing else needs wrapping. Plain `CREATE TABLE/INDEX/TYPE` and simple INSERTs are left unwrapped.

**8. Migrations are applied host-side, after Postgres is healthy and before services start.**
- **Dev:** `make dev-infra` runs `cd tools/migrate && go run . up` right after the `pg_isready` wait. New `make migrate-status` / `migrate-down` / `migrate-create NAME=…` operator verbs.
- **e2e:** `tests/e2e/run-all.sh` applies migrations before any script runs, so the suite is self-sufficient.
- **CI:** an "Apply database migrations" step in `ci.yml` runs between "Wait for Postgres" and the service build.
- **No compose migrator service.** Services run on the host, not in compose; the migrator runs the same way.

**9. The `init.sql` mount is removed from `docker-compose.yml`** and `infra/docker/postgres-init.sql` is deleted. The migrations directory is now the single source of truth for the schema; leaving the init script would create a second, drifting definition.

## Consequences

- **No more volume nukes for schema changes.** A new migration is `make migrate-create NAME=…`, write the SQL, `migrate up`. Local data survives.
- **Go data-migrations are available when needed.** goose supports Go-based migrations alongside SQL, so a backfill/transform that isn't expressible as idempotent DDL has a home — not used yet, but the door is open.
- **One shared migrations directory owns the schema.** The "each service owns its tables long-term" note in the old init.sql still holds as a future direction; for now the single `tools/migrate/migrations` dir is the one definition, replacing the single init.sql.
- **Existing databases converge automatically.** Because `00001` is idempotent, a developer on an old volume runs `migrate up` once and is tracked from then on — no reset required for the cut-over itself.
- **The baseline is large and frozen.** `00001_baseline.sql` is ~1000 lines and must never be edited (goose hashing aside, editing applied migrations is a footgun). Schema evolution happens in new files; the baseline is history.
- **goose's `goose_db_version` table now lives in the schema.** It is operational metadata (like `meter_checkpoint`/`notifier_checkpoint`), not tenant data, and is owned by the migrator.
- **`tools/migrate` is added to `go.work`, the `make build`/`test` loops, and the per-module CI lists**, matching `tools/diffcov`.
