package skillversions_test

// Live-DB check of Freeze / MakeLive / SnapshotLive against a migrated schema. Gated behind
// SKILLVERSIONS_IT=1 so it never runs in CI or make test; point DATABASE_URL at a
// scratch database (it writes and deletes one skill).

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/skills"
	"github.com/eyelock/collective/libs/skillversions"
)

type fixedKey []byte

func (k fixedKey) GetOrCreateWorkspaceKey(context.Context, uuid.UUID) ([]byte, error) { return k, nil }

func TestVersionsIntegration(t *testing.T) {
	if os.Getenv("SKILLVERSIONS_IT") != "1" {
		t.Skip("set SKILLVERSIONS_IT=1 (and DATABASE_URL) to run the live-DB snapshot check")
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
	keys := fixedKey(key)

	var wsID, collectiveID string
	if err := pool.QueryRow(ctx, `SELECT id::text, collective_id::text FROM workspaces LIMIT 1`).Scan(&wsID, &collectiveID); err != nil {
		t.Fatalf("need one workspace: %v", err)
	}
	ws := uuid.MustParse(wsID)
	encrypt := func(body string) ([]byte, []byte) {
		ct, iv, err := skills.Encrypt(ctx, ws, []byte(body), keys)
		if err != nil {
			t.Fatal(err)
		}
		return ct, iv
	}
	inTx := func(fn func(pgx.Tx) error) error {
		tx, err := pool.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if err := fn(tx); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	countVersions := func(skillID string) int {
		var n int
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM skill_versions WHERE skill_id = $1`, skillID).Scan(&n)
		return n
	}
	pointers := func(skillID string) (live, draft string) {
		var d *string
		if err := pool.QueryRow(ctx, `SELECT live_version_id::text, draft_version_id::text FROM skills WHERE id = $1`, skillID).Scan(&live, &d); err != nil {
			t.Fatal(err)
		}
		if d != nil {
			draft = *d
		}
		return live, draft
	}
	setBody := func(tx pgx.Tx, skillID, body string) error {
		ct, iv := encrypt(body)
		_, err := tx.Exec(ctx, `UPDATE skills SET body_encrypted = $2, body_iv = $3 WHERE id = $1`, skillID, ct, iv)
		return err
	}
	freeze := func(skillID, body string) string {
		var id string
		if err := inTx(func(tx pgx.Tx) error {
			if err := setBody(tx, skillID, body); err != nil {
				return err
			}
			var err error
			id, err = skillversions.Freeze(ctx, tx, keys, skillID, "")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	makeLive := func(skillID, versionID, actor string) (string, bool, error) {
		var from string
		var changed bool
		err := inTx(func(tx pgx.Tx) error {
			var err error
			from, changed, err = skillversions.MakeLive(ctx, tx, skillID, versionID, actor, "test")
			return err
		})
		return from, changed, err
	}
	transitions := func(skillID string) int {
		var n int
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM skill_version_transitions WHERE skill_id = $1`, skillID).Scan(&n)
		return n
	}

	// 1. A new skill and its first version, in one transaction.
	name := "snapshot-it-" + uuid.NewString()[:8]
	firstID := skillversions.NewID()
	var skillID string
	ct, iv := encrypt("v1 body")
	err = inTx(func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			INSERT INTO skills (workspace_id, collective_id, name, frontmatter, body_encrypted, body_iv, live_version_id)
			VALUES ($1, $2, $3, '{"name":"x"}', $4, $5, $6) RETURNING id::text`,
			wsID, collectiveID, name, ct, iv, firstID).Scan(&skillID); err != nil {
			return err
		}
		got, err := skillversions.SnapshotLive(ctx, tx, keys, skillID, "", "created")
		if err != nil {
			return err
		}
		if got != firstID {
			t.Errorf("first version id = %s, want the pre-assigned %s", got, firstID)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	defer func() { _, _ = pool.Exec(ctx, `DELETE FROM skills WHERE id = $1`, skillID) }()

	var hash string
	var seq int
	if err := pool.QueryRow(ctx, `SELECT content_hash, seq FROM skill_versions WHERE id = $1`, firstID).Scan(&hash, &seq); err != nil {
		t.Fatal(err)
	}
	want, _ := skills.ContentHash([]byte("v1 body"), []byte(`{"name":"x"}`), nil)
	if hash != want || seq != 1 {
		t.Errorf("first version: hash %s seq %d, want %s seq 1", hash, seq, want)
	}

	// 2. Re-encrypting identical text (fresh IV) freezes to live, minting nothing.
	if got := freeze(skillID, "v1 body"); got != firstID {
		t.Errorf("unchanged content froze to %s, want live %s", got, firstID)
	}
	if n := countVersions(skillID); n != 1 {
		t.Errorf("after an identical re-save: %d versions, want 1", n)
	}

	// 3. An edit freezes into a draft beside live; live does not move.
	secondID := freeze(skillID, "v2 body")
	live, draft := pointers(skillID)
	if secondID == firstID || live != firstID || draft != secondID {
		t.Errorf("after an edit: froze %s, live %s draft %s; want a new draft beside live %s", secondID, live, draft, firstID)
	}
	var parent string
	if err := pool.QueryRow(ctx, `SELECT seq, parent_version_id::text FROM skill_versions WHERE id = $1`, secondID).Scan(&seq, &parent); err != nil {
		t.Fatal(err)
	}
	if seq != 2 || parent != firstID {
		t.Errorf("draft: seq %d parent %s, want 2, %s", seq, parent, firstID)
	}
	if got := freeze(skillID, "v2 body"); got != secondID || countVersions(skillID) != 2 {
		t.Errorf("re-freezing the draft's content gave %s with %d versions, want %s and 2", got, countVersions(skillID), secondID)
	}

	// 4. Make live switches, clears the draft and logs the switch.
	from, changed, err := makeLive(skillID, secondID, "")
	if err != nil || !changed || from != firstID {
		t.Fatalf("make live: from %s changed %v err %v", from, changed, err)
	}
	live, draft = pointers(skillID)
	if live != secondID || draft != "" || transitions(skillID) != 1 {
		t.Errorf("after make live: live %s draft %q, %d transitions; want %s, none, 1", live, draft, transitions(skillID), secondID)
	}
	var actorKind string
	if err := pool.QueryRow(ctx, `SELECT actor_kind FROM skill_version_transitions WHERE skill_id = $1`, skillID).Scan(&actorKind); err != nil || actorKind != "system" {
		t.Errorf("transition actor_kind %q (%v), want system", actorKind, err)
	}

	// 5. Making the live version live again changes and logs nothing.
	if _, changed, err := makeLive(skillID, secondID, ""); err != nil || changed || transitions(skillID) != 1 {
		t.Errorf("repeat make live: changed %v err %v, %d transitions; want a no-op", changed, err, transitions(skillID))
	}

	// 6. Roll back to v1. The working copy still holds v2's text, so freezing
	// it re-adopts v2 as the draft instead of minting a duplicate.
	if _, changed, err := makeLive(skillID, firstID, uuid.NewString()); err != nil || !changed {
		t.Fatalf("roll back: changed %v err %v", changed, err)
	}
	if got := freeze(skillID, "v2 body"); got != secondID || countVersions(skillID) != 2 {
		t.Errorf("after rollback, freezing v2's content gave %s with %d versions, want %s and 2", got, countVersions(skillID), secondID)
	}
	if live, draft = pointers(skillID); live != firstID || draft != secondID {
		t.Errorf("after rollback + freeze: live %s draft %s, want %s and %s", live, draft, firstID, secondID)
	}

	// 7. Editing back to live's content clears the draft.
	if got := freeze(skillID, "v1 body"); got != firstID {
		t.Errorf("reverting the edit froze to %s, want live %s", got, firstID)
	}
	if _, draft = pointers(skillID); draft != "" {
		t.Errorf("reverted edit left draft %s", draft)
	}

	// 8. A version of another skill (or none) cannot be made live.
	if _, _, err := makeLive(skillID, uuid.NewString(), ""); !errors.Is(err, skillversions.ErrVersionNotFound) {
		t.Errorf("foreign version: err %v, want ErrVersionNotFound", err)
	}

	// 4. A skill cannot commit without its live version.
	err = inTx(func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO skills (workspace_id, collective_id, name, frontmatter, body_encrypted, body_iv, live_version_id)
			VALUES ($1, $2, $3, '{}', $4, $5, $6)`,
			wsID, collectiveID, name+"-orphan", ct, iv, skillversions.NewID())
		return err
	})
	if err == nil {
		t.Error("a skill whose live version does not exist was committed")
	}

	// 5. Deleting the skill takes its versions with it.
	if _, err := pool.Exec(ctx, `DELETE FROM skills WHERE id = $1`, skillID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if n := countVersions(skillID); n != 0 {
		t.Errorf("after delete: %d versions remain", n)
	}
}
