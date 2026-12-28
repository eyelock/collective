package main

// Live-DB check that Gold enrollment needs Silver on the live version's own
// content (ADR-0146 §1, ADR-0186 §5): a draft's pass or an earlier version's
// doesn't count. Gated behind GOLD_IT=1 so it never runs in CI or make test;
// point DATABASE_URL at a migrated scratch database.

import (
	"context"
	"crypto/rand"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/skills"
	"github.com/eyelock/collective/libs/skillversions"
)

type goldITKey []byte

func (k goldITKey) GetOrCreateWorkspaceKey(context.Context, uuid.UUID) ([]byte, error) { return k, nil }

func TestGoldGateIntegration(t *testing.T) {
	if os.Getenv("GOLD_IT") != "1" {
		t.Skip("set GOLD_IT=1 (and DATABASE_URL) to run the live-DB Gold gate check")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	keys := goldITKey(key)
	store := pgxGoldStore{pool: pool}

	var wsID, collectiveID string
	if err := pool.QueryRow(ctx, `SELECT id::text, collective_id::text FROM workspaces LIMIT 1`).Scan(&wsID, &collectiveID); err != nil {
		t.Fatal(err)
	}
	inTx := func(fn func(pgx.Tx) error) {
		t.Helper()
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if err := fn(tx); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	setBody := func(skillID, body string) {
		t.Helper()
		ct, iv, err := skills.Encrypt(ctx, uuid.MustParse(wsID), []byte(body), keys)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE skills SET body_encrypted = $2, body_iv = $3 WHERE id = $1`, skillID, ct, iv); err != nil {
			t.Fatal(err)
		}
	}
	passSilver := func(skillID, versionID string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `
			INSERT INTO skill_evals (skill_id, collective_id, kind, status, content_hash, skill_version_id)
			SELECT $1, $2, 'silver', 'passed', content_hash, id FROM skill_versions WHERE id = $3`,
			skillID, collectiveID, versionID); err != nil {
			t.Fatal(err)
		}
	}
	gate := func(skillID string) bool {
		t.Helper()
		ok, err := store.HasPassingSilver(ctx, skillID, collectiveID)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}

	// v1 live.
	var skillID, v1 string
	ct, iv, _ := skills.Encrypt(ctx, uuid.MustParse(wsID), []byte("v1"), keys)
	inTx(func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			INSERT INTO skills (workspace_id, collective_id, name, frontmatter, body_encrypted, body_iv, live_version_id)
			VALUES ($1, $2, $3, '{}', $4, $5, $6) RETURNING id::text`,
			wsID, collectiveID, "it-gold-"+uuid.NewString()[:8], ct, iv, skillversions.NewID(),
		).Scan(&skillID); err != nil {
			return err
		}
		v1, err = skillversions.SnapshotLive(ctx, tx, keys, skillID, "", "created")
		return err
	})
	if gate(skillID) {
		t.Fatal("no Silver at all, yet the gate opened")
	}

	// A draft passes Silver: live still hasn't.
	setBody(skillID, "v2")
	var v2 string
	inTx(func(tx pgx.Tx) error {
		v2, err = skillversions.Freeze(ctx, tx, keys, skillID, "")
		return err
	})
	passSilver(skillID, v2)
	if gate(skillID) {
		t.Error("a draft's Silver opened the Gold gate for live")
	}

	// The draft goes live: its Silver now counts.
	inTx(func(tx pgx.Tx) error {
		_, _, err := skillversions.MakeLive(ctx, tx, skillID, v2, "", "make live")
		return err
	})
	if !gate(skillID) {
		t.Error("live v2 passed Silver, yet the gate stayed shut")
	}

	// Roll back to v1, which never passed: shut again.
	inTx(func(tx pgx.Tx) error {
		_, _, err := skillversions.MakeLive(ctx, tx, skillID, v1, "", "roll back")
		return err
	})
	if gate(skillID) {
		t.Error("after rolling back to an unproven v1, v2's Silver still opened the gate")
	}
}
