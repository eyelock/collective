// Command migrate is a thin CLI over goose used as a library.
//
// It owns the Collective database schema as a sequence of SQL migrations
// embedded into this binary (see ./migrations). Services connect with pgx;
// goose needs a database/sql handle, so we open one through pgx's stdlib
// driver. The same DATABASE_URL the services read drives this tool.
//
// Subcommands:
//
//	migrate up                 — apply all pending migrations
//	migrate down               — roll back the most recent migration
//	migrate status             — show applied/pending migrations
//	migrate create <name> sql  — scaffold a new timestamped SQL migration
//	migrate version            — print the current DB schema version
//	migrate erd                — print a Mermaid ER diagram of the live schema
//
// Exit status is non-zero on any error.
package main

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"
	// pgx's database/sql driver — registers the "pgx" driver name. Services
	// use pgxpool directly; goose only speaks database/sql, so we bridge here.
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
)

// Migrations are baked into the binary so `migrate up` works from any cwd and
// in CI without the source tree present. `create` writes to the on-disk dir
// (goose's generator needs a real directory) — see migrationsDir below.
//
//go:embed migrations/*.sql
var embeddedMigrations embed.FS

const (
	// defaultDSN mirrors the services' default (services/registry/main.go).
	defaultDSN = "postgres://collective:dev@localhost:5432/collective?sslmode=disable"
	// migrationsDir is the directory goose reads inside the embed FS, and the
	// on-disk path `create` scaffolds into (relative to this module root).
	migrationsDir = "migrations"
)

func usage() {
	fmt.Fprint(os.Stderr, `usage: migrate <command> [args]

commands:
  up                   apply all pending migrations
  down                 roll back the most recent migration
  status               show migration status
  create <name> sql    scaffold a new timestamped SQL migration
  version              print the current DB schema version
  erd                  print a Mermaid ER diagram of the live schema

DATABASE_URL selects the target database (default: local dev DSN).
`)
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "migrate: "+err.Error())
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		usage()
		return fmt.Errorf("no command given")
	}
	cmd := args[0]
	cmdArgs := args[1:]

	if err := goose.SetDialect("postgres"); err != nil {
		return fmt.Errorf("set dialect: %w", err)
	}

	// `create` operates on the on-disk migrations directory, not the embed FS:
	// goose's generator writes a new file, which it cannot do into an embed.FS.
	if cmd == "create" {
		return goose.RunContext(context.Background(), "create", nil, migrationsDir, cmdArgs...)
	}

	// Every other command runs against the database using the embedded files.
	goose.SetBaseFS(embeddedMigrations)

	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		dsn = defaultDSN
	}

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return fmt.Errorf("open db: %w", err)
	}
	defer func() { _ = db.Close() }()

	ctx := context.Background()

	// `erd` is read-only: introspect the live schema and print a Mermaid diagram.
	if cmd == "erd" {
		return generateERD(ctx, db, os.Stdout)
	}

	// `up` allows out-of-order ("missing") migrations. We develop across several
	// git worktrees that share ONE dev Postgres, and branches author migrations
	// independently. The moment branch A's migration (a higher version) is applied
	// to the shared DB, branch B's older-but-unapplied migration looks "missing"
	// to goose's default strict ordering, and `migrate up` hard-fails with
	// "found N missing migrations before current version" — blocking `make dev`
	// for everyone. allow-missing applies the stragglers in version order instead.
	// Safe in CI/release too: nothing is "missing" on a clean forward DB, so this
	// only ever changes behaviour in the parallel-branch dev case it's meant for.
	// (Migrations must stay independent — the discipline that makes this sound.)
	if cmd == "up" {
		if err := goose.UpContext(ctx, db, migrationsDir, goose.WithAllowMissing()); err != nil {
			return fmt.Errorf("up: %w", err)
		}
		// River owns its own schema (river_jobs et al). It ships an idempotent
		// migrator that applies only the versions a DB is missing, so we run it as
		// the dedicated step after goose (ADR-0140 §5) — the migrate tool stays the
		// single migration authority rather than the gateway doing DDL at boot.
		if err := migrateRiver(ctx, dsn); err != nil {
			return err
		}
		return nil
	}

	if err := goose.RunContext(ctx, cmd, db, migrationsDir, cmdArgs...); err != nil {
		return fmt.Errorf("%s: %w", cmd, err)
	}
	return nil
}

// migrateRiver applies River's own Postgres schema (ADR-0140). River's migrator
// is idempotent — it reads river_migration and applies only missing versions —
// so this is a no-op once the schema is current. Uses a short-lived pgxpool
// because River's driver speaks pgx, not database/sql.
func migrateRiver(ctx context.Context, dsn string) error {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return fmt.Errorf("river: open pool: %w", err)
	}
	defer pool.Close()
	migrator, err := rivermigrate.New(riverpgxv5.New(pool), nil)
	if err != nil {
		return fmt.Errorf("river: new migrator: %w", err)
	}
	if _, err := migrator.Migrate(ctx, rivermigrate.DirectionUp, nil); err != nil {
		return fmt.Errorf("river: migrate up: %w", err)
	}
	return nil
}
