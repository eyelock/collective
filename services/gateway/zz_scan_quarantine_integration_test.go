package main

// Live-DB check that only a scan of the live content moves a quarantined import
// (ADR-0152 §3, ADR-0186 §7), and that concurrent freezes don't exhaust the
// pool. Gated behind SCAN_IT=1 so it never runs in CI or make test; point
// DATABASE_URL at a migrated scratch database.

import (
	"context"
	"crypto/rand"
	"log/slog"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/skills"
	"github.com/eyelock/collective/libs/skillversions"
	"github.com/eyelock/collective/services/gateway/internal/workspacekey"
)

func TestScanQuarantineIntegration(t *testing.T) {
	if os.Getenv("SCAN_IT") != "1" {
		t.Skip("set SCAN_IT=1 (and DATABASE_URL) to run the live-DB quarantine check")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	rootKey := make([]byte, 32)
	if _, err := rand.Read(rootKey); err != nil {
		t.Fatal(err)
	}
	var collectiveID, wsID string
	if err := pool.QueryRow(ctx, `SELECT collective_id::text FROM partners LIMIT 1`).Scan(&collectiveID); err != nil {
		t.Fatalf("need a partner: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO workspaces (collective_id, slug, display_name, owner_scope) VALUES ($1, $2, $2, 'collective') RETURNING id::text`,
		collectiveID, "it-scan-"+uuid.NewString()[:8]).Scan(&wsID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM workspaces WHERE id = $1`, wsID) })
	keys := &workspacekey.PgxKeyStore{Pool: pool, RootKey: rootKey}
	loader := pgxEvalSkillLoader{pool: pool, keyStore: keys, logger: slog.Default()}
	scans := pgxSecurityScanStore{pool: pool}

	encrypt := func(body string) ([]byte, []byte) {
		t.Helper()
		ct, iv, err := skills.Encrypt(ctx, uuid.MustParse(wsID), []byte(body), keys)
		if err != nil {
			t.Fatal(err)
		}
		return ct, iv
	}
	// quarantined creates an import awaiting its scan, live on its first content.
	quarantined := func(name string) string {
		t.Helper()
		ct, iv := encrypt("from upstream")
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		var id string
		if err := tx.QueryRow(ctx, `
			INSERT INTO skills (workspace_id, collective_id, name, body_encrypted, body_iv, live_version_id, import_status)
			VALUES ($1, $2, $3, $4, $5, $6, 'scanning') RETURNING id::text`,
			wsID, collectiveID, name, ct, iv, skillversions.NewID()).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if _, err := skillversions.SnapshotLive(ctx, tx, keys, id, "", "created"); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		return id
	}
	edit := func(id, body string) {
		t.Helper()
		ct, iv := encrypt(body)
		if _, err := pool.Exec(ctx, `UPDATE skills SET body_encrypted = $2, body_iv = $3 WHERE id = $1`, id, ct, iv); err != nil {
			t.Fatal(err)
		}
	}
	// scan freezes the working copy, as the handler does, and finishes a scan of it.
	scan := func(id, verdict string) {
		t.Helper()
		sk, ok := loader.freezeSkillForEval(ctx, id, collectiveID, "")
		if !ok {
			t.Fatal("freeze failed")
		}
		scanID, err := scans.InsertScan(ctx, id, collectiveID, "", sk.ContentHash, []string{"skillspector"})
		if err != nil {
			t.Fatal(err)
		}
		if err := scans.CompleteResult(ctx, scanID, "skillspector", AdapterResult{Status: verdict}); err != nil {
			t.Fatal(err)
		}
		if err := scans.FinalizeScan(ctx, scanID); err != nil {
			t.Fatal(err)
		}
	}
	want := func(id, status string) {
		t.Helper()
		var got string
		if err := pool.QueryRow(ctx, `SELECT import_status FROM skills WHERE id = $1`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != status {
			t.Fatalf("import_status = %q, want %q", got, status)
		}
	}

	for verdict, after := range map[string]string{"passed": "active", "flagged": "rejected"} {
		id := quarantined("q-" + verdict)
		edit(id, "a draft nobody made live")
		scan(id, verdict)
		want(id, "scanning")
		edit(id, "from upstream")
		scan(id, verdict)
		want(id, after)
	}

	var ids []string
	for _, n := range []string{"1", "2", "3", "4", "5", "6", "7", "8"} {
		id := quarantined("c-" + n)
		edit(id, "changed "+n)
		ids = append(ids, id)
	}
	deadline, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, ok := loader.freezeSkillForEval(deadline, id, collectiveID, ""); !ok {
				t.Error("concurrent freeze failed")
			}
		}()
	}
	wg.Wait()
}
