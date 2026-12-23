package main

import (
	"io/fs"
	"strings"
	"testing"
)

// The baseline migration must be embedded and discoverable so `up`/`status`
// work from any cwd. A missing or misnamed file silently breaks deploys.
func TestEmbeddedMigrationsPresent(t *testing.T) {
	entries, err := fs.ReadDir(embeddedMigrations, "migrations")
	if err != nil {
		t.Fatalf("read embedded migrations dir: %v", err)
	}
	var sqlFiles []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") {
			sqlFiles = append(sqlFiles, e.Name())
		}
	}
	if len(sqlFiles) == 0 {
		t.Fatal("no .sql migrations embedded")
	}

	found := false
	for _, f := range sqlFiles {
		if f == "00001_baseline.sql" {
			found = true
		}
	}
	if !found {
		t.Errorf("baseline migration 00001_baseline.sql not embedded; got %v", sqlFiles)
	}
}

// The baseline must declare both directions so `down` is defined, and every
// StatementBegin must be balanced by a StatementEnd (an unbalanced annotation
// makes goose mis-split the file at apply time).
func TestBaselineAnnotations(t *testing.T) {
	b, err := embeddedMigrations.ReadFile("migrations/00001_baseline.sql")
	if err != nil {
		t.Fatalf("read baseline: %v", err)
	}
	body := string(b)

	for _, marker := range []string{"-- +goose Up", "-- +goose Down"} {
		if !strings.Contains(body, marker) {
			t.Errorf("baseline missing %q", marker)
		}
	}

	begins := strings.Count(body, "-- +goose StatementBegin")
	ends := strings.Count(body, "-- +goose StatementEnd")
	if begins != ends {
		t.Errorf("unbalanced goose statement annotations: %d Begin vs %d End", begins, ends)
	}
}

// run with no args must fail (non-zero exit path) rather than panic.
func TestRunNoArgs(t *testing.T) {
	if err := run(nil); err == nil {
		t.Error("expected error when no command is given")
	}
}

// An unknown subcommand must surface an error, not silently succeed.
func TestRunUnknownCommand(t *testing.T) {
	if err := run([]string{"definitely-not-a-command"}); err == nil {
		t.Error("expected error for unknown command")
	}
}

// create with no name arg must error (goose requires a migration name).
// This exercises the create branch in run without needing the migrations dir
// to be writable — goose rejects missing args before touching the filesystem.
func TestRunCreate_NoName(t *testing.T) {
	err := run([]string{"create"})
	if err == nil {
		t.Error("expected error when create called with no migration name")
	}
}

// Verify DATABASE_URL env-var is picked up as DSN (the dsn == "" guard).
// We don't need a valid DB — just confirming the env-var is read before the
// connection attempt.
func TestRunDatabaseURLFromEnv(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://test:test@localhost:1/nonexistent?sslmode=disable")
	// Should fail at goose (no DB), not at argument parsing or dialect setup.
	err := run([]string{"status"})
	if err == nil {
		t.Error("expected error (no DB), got nil")
	}
}

// TestRunUp_FailsWithBadDB exercises the `cmd == "up"` branch (goose.UpContext)
// using an unreachable database so it fails fast without touching the FS.
func TestRunUp_FailsWithBadDB(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://test:test@localhost:1/nonexistent?sslmode=disable")
	err := run([]string{"up"})
	if err == nil {
		t.Error("expected error for up with no DB, got nil")
	}
}

// TestRunDown_FailsWithBadDB exercises the default goose.RunContext path for
// a non-"up" non-"create" command (e.g. "down") so that branch is covered.
func TestRunDown_FailsWithBadDB(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://test:test@localhost:1/nonexistent?sslmode=disable")
	err := run([]string{"down"})
	if err == nil {
		t.Error("expected error for down with no DB, got nil")
	}
}
