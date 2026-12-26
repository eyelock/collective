package main

// Live-DB checks of the version invariants a fake store can't hold: live skill
// names are unique in a workspace, making a cleanly scanned version live
// releases a quarantined import, and concurrent make-lives don't exhaust the
// pool. Gated behind MARKETPLACE_IT=1; point DATABASE_URL at a migrated scratch
// database.

import (
	"context"
	"crypto/rand"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/skills"
)

func TestLiveNamesAndQuarantineIntegration(t *testing.T) {
	if os.Getenv("MARKETPLACE_IT") != "1" {
		t.Skip("set MARKETPLACE_IT=1 (and DATABASE_URL) to run the live-DB name check")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 4 // pgx's default on a host with up to 4 CPUs
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	rootKey := make([]byte, 32)
	if _, err := rand.Read(rootKey); err != nil {
		t.Fatal(err)
	}

	var collectiveID, partnerID, wsID string
	if err := pool.QueryRow(ctx, `SELECT collective_id::text, id::text FROM partners LIMIT 1`).Scan(&collectiveID, &partnerID); err != nil {
		t.Fatalf("need a partner: %v", err)
	}
	// A workspace of its own, so its key is wrapped by this test's root key.
	slug := "it-names-" + uuid.NewString()[:8]
	if err := pool.QueryRow(ctx,
		`INSERT INTO workspaces (collective_id, slug, display_name, owner_scope) VALUES ($1, $2, $2, 'collective') RETURNING id::text`,
		collectiveID, slug).Scan(&wsID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM workspaces WHERE id = $1`, wsID) })

	keys := &pgxKeyStore{pool: pool, rootKey: rootKey}
	st := pgxPluginStore{pool: pool, keyStore: keys}
	vs := pgxSkillVersionStore{pool: pool, keyStore: keys}
	ws := uuid.MustParse(wsID)
	encrypt := func(body string) ([]byte, []byte) {
		t.Helper()
		ct, iv, err := skills.Encrypt(ctx, ws, []byte(body), keys)
		if err != nil {
			t.Fatal(err)
		}
		return ct, iv
	}
	fm := []byte(`{"description":"d"}`)
	create := func(name string) (skillRow, error) {
		ct, iv := encrypt("body of " + name)
		return st.CreateSkill(ctx, wsID, collectiveID, name, fm, ct, iv, "")
	}
	mustCreate := func(name string) string {
		t.Helper()
		sk, err := create(name)
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		return sk.ID
	}
	rename := func(id, name, body string) error {
		ct, iv := encrypt(body)
		return st.UpdateSkill(ctx, id, name, fm, ct, iv, "")
	}
	wantTaken := func(what string, err error) {
		t.Helper()
		if !isSkillNameTaken(err) {
			t.Fatalf("%s: err = %v, want the name refused", what, err)
		}
	}

	// Renaming without making it live keeps the old name taken.
	first := mustCreate("a")
	if err := rename(first, "b", "renamed"); err != nil {
		t.Fatal(err)
	}
	_, err = create("a")
	wantTaken("create under a live name", err)
	other := mustCreate("c")
	wantTaken("rename onto a live name", rename(other, "a", "x"))
	wantTaken("rename onto a working name", rename(other, "b", "x"))
	wantTaken("import draft onto a live name", func() error {
		ct, iv := encrypt("x")
		_, err := st.ImportSkillDraft(ctx, other, "a", fm, ct, iv, nil, partnerID)
		return err
	}())
	if err := rename(other, "c", "edited"); err != nil {
		t.Fatalf("saving under its own name: %v", err)
	}

	// Once the rename is live the old name is free, and can't be rolled back to
	// while another skill holds it.
	var v1 string
	if err := pool.QueryRow(ctx, `SELECT live_version_id::text FROM skills WHERE id = $1`, first).Scan(&v1); err != nil {
		t.Fatal(err)
	}
	if _, err := vs.MakeSkillLive(ctx, first, "", partnerID, "make live"); err != nil {
		t.Fatal(err)
	}
	second := mustCreate("a")
	_, err = vs.MakeSkillLive(ctx, first, v1, partnerID, "roll back")
	wantTaken("roll back to a taken name", err)

	// A skill keeps saving under a working name another skill has since rolled
	// back to, and is refused only when it tries to make that name live.
	if err := rename(second, "d", "moved on"); err != nil {
		t.Fatal(err)
	}
	if _, err := vs.MakeSkillLive(ctx, second, "", partnerID, "make live"); err != nil {
		t.Fatal(err)
	}
	if err := rename(other, "a", "wants the free name"); err != nil {
		t.Fatal(err)
	}
	if _, err := vs.MakeSkillLive(ctx, first, v1, partnerID, "roll back"); err != nil {
		t.Fatalf("roll back to a name only a working copy holds: %v", err)
	}
	if err := rename(other, "a", "still saving"); err != nil {
		t.Fatalf("saving under the working name it already has: %v", err)
	}
	_, err = vs.MakeSkillLive(ctx, other, "", partnerID, "make live")
	wantTaken("make live onto a rolled-back name", err)
	if err := rename(other, "c", "back to its own"); err != nil {
		t.Fatal(err)
	}

	// A cleanly scanned draft releases a quarantined import when made live.
	imported := mustCreate("imported")
	if _, err := pool.Exec(ctx, `UPDATE skills SET import_status = 'scanning' WHERE id = $1`, imported); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO skill_external_imports (skill_id, source_url, resolved_commit, imported_by)
		VALUES ($1, 'https://example.invalid/r.git', 'c1', $2)`, imported, partnerID); err != nil {
		t.Fatal(err)
	}
	if err := rename(imported, "imported", "edited upstream content"); err != nil {
		t.Fatal(err)
	}
	state, err := vs.SkillVersionState(ctx, imported)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO skill_security_scans (skill_id, collective_id, status, content_hash)
		VALUES ($1, $2, 'clean', $3)`, imported, collectiveID, state.WorkingHash); err != nil {
		t.Fatal(err)
	}
	if _, err := vs.MakeSkillLive(ctx, imported, "", partnerID, "make live"); err != nil {
		t.Fatal(err)
	}
	if status, err := st.GetSkillImportStatus(ctx, imported); err != nil || status != "active" {
		t.Fatalf("import_status = %q, %v; want active", status, err)
	}

	// Freeze reads the workspace key on its own transaction, so more concurrent
	// make-lives than the pool has connections all finish.
	ids := []string{first, second, other}
	for _, n := range []string{"e", "f", "g", "h", "i"} {
		ids = append(ids, mustCreate(n))
	}
	for _, id := range ids {
		ct, iv := encrypt("concurrent " + id)
		if _, err := pool.Exec(ctx, `UPDATE skills SET body_encrypted = $2, body_iv = $3 WHERE id = $1`, id, ct, iv); err != nil {
			t.Fatal(err)
		}
	}
	deadline, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := vs.MakeSkillLive(deadline, id, "", partnerID, "make live"); err != nil {
				t.Errorf("concurrent make live: %v", err)
			}
		}()
	}
	wg.Wait()
}
