package main

// Live-DB check of the ADR-0186 tripwire "the same plaintext installed into two
// workspaces yields equal content_hash", through the real install path
// (GetLiveSkillWithBody → re-encrypt → CreateInstalledSkill). Gated behind
// MARKETPLACE_IT=1 so it never runs in CI or make test; point DATABASE_URL at
// a migrated scratch database.

import (
	"context"
	"crypto/rand"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/skills"
)

type itFixedKey []byte

func (k itFixedKey) GetOrCreateWorkspaceKey(context.Context, uuid.UUID) ([]byte, error) {
	return k, nil
}

func TestInstallCopyIntegration(t *testing.T) {
	if os.Getenv("MARKETPLACE_IT") != "1" {
		t.Skip("set MARKETPLACE_IT=1 (and DATABASE_URL) to run the live-DB install-copy check")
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
	keys := itFixedKey(key)
	st := pgxPluginStore{pool: pool, keyStore: keys}

	var collectiveID string
	var ws []string
	rows, err := pool.Query(ctx, `SELECT id::text, collective_id::text FROM workspaces ORDER BY id LIMIT 3`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id, &collectiveID); err != nil {
			t.Fatal(err)
		}
		ws = append(ws, id)
	}
	rows.Close()
	if len(ws) < 3 {
		t.Fatalf("need three workspaces in one collective, found %d", len(ws))
	}

	const body = "# Install me\n\nThe same words in every workspace.\n"
	ct, iv, err := skills.Encrypt(ctx, uuid.MustParse(ws[0]), []byte(body), keys)
	if err != nil {
		t.Fatal(err)
	}
	name := "it-install-" + uuid.NewString()[:8]
	src, err := st.CreateSkill(ctx, ws[0], collectiveID, name, []byte(`{"description":"d"}`), ct, iv, "")
	if err != nil {
		t.Fatal(err)
	}
	// Evals arrive after creation and go live with it, as an import does.
	if err := st.SetSkillEvalsJSONIfEmpty(ctx, src.ID, []byte(`[{"prompt":"p","expect":"e"}]`)); err != nil {
		t.Fatal(err)
	}
	// An unpublished edit must not travel.
	ct2, iv2, _ := skills.Encrypt(ctx, uuid.MustParse(ws[0]), []byte("draft words"), keys)
	if err := st.UpdateSkill(ctx, src.ID, name, []byte(`{"description":"d"}`), ct2, iv2, ""); err != nil {
		t.Fatal(err)
	}

	live, err := st.GetLiveSkillWithBody(ctx, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if live.VersionID == "" || len(live.EvalsJSON) == 0 {
		t.Fatalf("live read = version %q evals %s; want both", live.VersionID, live.EvalsJSON)
	}
	plain, err := skills.Decrypt(ctx, uuid.MustParse(ws[0]), live.BodyEncrypted, live.BodyIV, keys)
	if err != nil || string(plain) != body {
		t.Fatalf("live body = %q (%v), want the published body", plain, err)
	}

	hashOf := func(skillID string) string {
		t.Helper()
		var h string
		if err := pool.QueryRow(ctx, `
			SELECT v.content_hash FROM skills s JOIN skill_versions v ON v.id = s.live_version_id
			WHERE s.id = $1`, skillID).Scan(&h); err != nil {
			t.Fatal(err)
		}
		return h
	}
	want := hashOf(src.ID)

	for _, dst := range ws[1:] {
		dct, div, err := skills.Encrypt(ctx, uuid.MustParse(dst), plain, keys)
		if err != nil {
			t.Fatal(err)
		}
		id, err := st.CreateInstalledSkill(ctx, installedSkill{
			WorkspaceID: dst, CollectiveID: collectiveID,
			Name: live.Name, Frontmatter: live.Frontmatter,
			BodyEncrypted: dct, BodyIV: div, EvalsJSON: live.EvalsJSON,
			SourceSkillID: src.ID, SourceVersionID: live.VersionID, ImportedGrade: "bronze",
		})
		if err != nil {
			t.Fatalf("install into %s: %v", dst, err)
		}
		if got := hashOf(id); got != want {
			t.Errorf("copy in %s has content_hash %s, source live has %s", dst, got, want)
		}
		var fromSkill, fromVersion, grade string
		var seq int
		if err := pool.QueryRow(ctx, `
			SELECT s.imported_from_skill_id::text, s.imported_from_version_id::text, s.imported_grade, v.seq
			FROM skills s JOIN skill_versions v ON v.id = s.live_version_id WHERE s.id = $1`, id,
		).Scan(&fromSkill, &fromVersion, &grade, &seq); err != nil {
			t.Fatal(err)
		}
		if fromSkill != src.ID || fromVersion != live.VersionID || grade != "bronze" || seq != 1 {
			t.Errorf("provenance = skill %s version %s grade %q, first seq %d", fromSkill, fromVersion, grade, seq)
		}
	}
}
