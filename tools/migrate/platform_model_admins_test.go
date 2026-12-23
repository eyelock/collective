package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
)

// Live-Postgres tests for the platform model-admin grants (ADR-0150). Each
// runs the real migrations on a scratch database of its own, created on the
// server DEMO_SEED_DSN points at, with no development seed applied.

// beforePlatformAdminAccounts is the last schema version that keyed grants on
// a username.
const beforePlatformAdminAccounts int64 = 20261213220000

func scratchDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("DEMO_SEED_DSN")
	if dsn == "" {
		t.Skip("DEMO_SEED_DSN not set — skipping live-DB test")
	}
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	name := fmt.Sprintf("migrate_test_%d", time.Now().UnixNano())
	if _, err := admin.Exec("CREATE DATABASE " + name); err != nil {
		t.Fatalf("create database: %v", err)
	}
	t.Cleanup(func() { _, _ = admin.Exec("DROP DATABASE " + name + " WITH (FORCE)") })

	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	u.Path = "/" + name
	db, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatalf("open scratch: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	goose.SetBaseFS(embeddedMigrations)
	t.Cleanup(func() { goose.SetBaseFS(nil) })
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatalf("dialect: %v", err)
	}
	return db
}

func upTo(t *testing.T, db *sql.DB, version int64) {
	t.Helper()
	if err := goose.UpToContext(context.Background(), db, migrationsDir, version); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
}

func up(t *testing.T, db *sql.DB) {
	t.Helper()
	if err := goose.UpContext(context.Background(), db, migrationsDir); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
}

func mustExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("exec %s: %v", q, err)
	}
}

func count(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", q, err)
	}
	return n
}

func TestPlatformModelAdmins_FreshDatabaseHasNone(t *testing.T) {
	db := scratchDB(t)
	up(t, db)
	if n := count(t, db, `SELECT count(*) FROM platform_model_admins`); n != 0 {
		t.Fatalf("platform_model_admins has %d rows after all migrations, want 0", n)
	}
}

func TestPlatformModelAdmins_UpgradeRemovesSeededRow(t *testing.T) {
	db := scratchDB(t)
	upTo(t, db, beforePlatformAdminAccounts)
	if n := count(t, db, `SELECT count(*) FROM platform_model_admins WHERE username='kai' AND granted_by=''`); n != 1 {
		t.Fatalf("pre-upgrade seeded rows = %d, want 1", n)
	}
	up(t, db)
	if n := count(t, db, `SELECT count(*) FROM platform_model_admins`); n != 0 {
		t.Fatalf("rows after upgrade = %d, want 0", n)
	}
}

// Grants held only a username: one that matches exactly one partner is carried
// over to that account, any other is dropped. Down and up again also works.
func TestPlatformModelAdmins_UpgradeCarriesOnlyUnambiguousGrants(t *testing.T) {
	db := scratchDB(t)
	upTo(t, db, beforePlatformAdminAccounts)
	mustExec(t, db, `INSERT INTO collectives (slug, name, hostname) VALUES ('c9','Nine','c9.test')`)
	// noor is unique; sam exists in two collectives; ghost has no partner.
	mustExec(t, db, `INSERT INTO partners (collective_id, username, display_name)
		SELECT id, 'sam', 'Sam' FROM collectives WHERE slug='c9'`)
	mustExec(t, db, `INSERT INTO platform_model_admins (username, granted_by)
		VALUES ('noor','kai'), ('sam','kai'), ('ghost','kai')`)
	up(t, db)

	const carried = `
		SELECT count(*) FROM platform_model_admins a
		JOIN partners p ON p.collective_id = a.collective_id AND p.id = a.partner_id
		WHERE p.username = 'noor' AND a.granted_by = 'kai'`
	if n := count(t, db, carried); n != 1 {
		t.Errorf("noor's grant carried over = %d, want 1", n)
	}
	if n := count(t, db, `SELECT count(*) FROM platform_model_admins`); n != 1 {
		t.Errorf("grants after upgrade = %d, want only noor's", n)
	}

	if err := goose.DownToContext(context.Background(), db, migrationsDir, beforePlatformAdminAccounts); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	if n := count(t, db, `SELECT count(*) FROM platform_model_admins WHERE username='noor'`); n != 1 {
		t.Errorf("after down, noor rows = %d, want 1", n)
	}
	up(t, db)
}
