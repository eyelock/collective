package main

// Live-DB check of re-import as a draft (ADR-0186 §7): upstream content
// becomes a draft while live keeps serving, an imported skill's version goes
// live only with a clean scan of its own content, and a shadow candidate is
// promoted only when its scan hashed exactly what the draft holds. Gated
// behind MARKETPLACE_IT=1 with the install-copy check; point DATABASE_URL at
// a migrated scratch database.

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/skills"
)

func TestImportDraftIntegration(t *testing.T) {
	if os.Getenv("MARKETPLACE_IT") != "1" {
		t.Skip("set MARKETPLACE_IT=1 (and DATABASE_URL) to run the live-DB import-draft check")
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
	vs := pgxSkillVersionStore{pool: pool, keyStore: keys}

	var wsID, collectiveID, partnerID string
	if err := pool.QueryRow(ctx, `
		SELECT w.id::text, w.collective_id::text, p.id::text
		FROM workspaces w JOIN partners p ON p.collective_id = w.collective_id LIMIT 1`,
	).Scan(&wsID, &collectiveID, &partnerID); err != nil {
		t.Fatalf("need a workspace and a partner: %v", err)
	}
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
	evals := []byte(`[{"prompt":"p","expect":"e"}]`)

	name := "it-import-" + uuid.NewString()[:8]
	ct, iv := encrypt("v1 from upstream")
	sk, err := st.CreateSkill(ctx, wsID, collectiveID, name, fm, ct, iv, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE skills SET import_status = 'active' WHERE id = $1`, sk.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO skill_external_imports (skill_id, source_url, resolved_commit, imported_by)
		VALUES ($1, 'https://example.invalid/r.git', 'c1', $2)`, sk.ID, partnerID); err != nil {
		t.Fatal(err)
	}
	liveOf := func() (string, int) {
		t.Helper()
		var id string
		var seq int
		if err := pool.QueryRow(ctx, `
			SELECT v.id::text, v.seq FROM skills s JOIN skill_versions v ON v.id = s.live_version_id
			WHERE s.id = $1`, sk.ID).Scan(&id, &seq); err != nil {
			t.Fatal(err)
		}
		return id, seq
	}
	v1, _ := liveOf()

	// Upstream moves: the fetched content is a draft, evals fill the empty suite.
	ct, iv = encrypt("v2 from upstream")
	seq, err := st.ImportSkillDraft(ctx, sk.ID, name, fm, ct, iv, evals, partnerID)
	if err != nil {
		t.Fatal(err)
	}
	if _, liveSeq := liveOf(); seq != 2 || liveSeq != 1 {
		t.Fatalf("draft seq %d, live seq %d; want a v2 draft beside live v1", seq, liveSeq)
	}
	state, err := vs.SkillVersionState(ctx, sk.ID)
	if err != nil || !state.Unpublished || state.DraftSeq != 2 {
		t.Fatalf("state = %+v (%v); want unpublished draft v2", state, err)
	}

	// No clean scan of v2 yet: Make live refuses, and live does not move.
	if _, err := vs.MakeSkillLive(ctx, sk.ID, "", partnerID, "make live"); !errors.Is(err, errShieldNotClean) {
		t.Fatalf("make live before a clean scan: err = %v, want errShieldNotClean", err)
	}
	if id, _ := liveOf(); id != v1 {
		t.Fatal("a refused make-live moved live")
	}
	// A clean shadow scan doesn't count either; a clean real scan does.
	var hash string
	if err := pool.QueryRow(ctx, `SELECT content_hash FROM skill_versions WHERE skill_id = $1 AND seq = 2`, sk.ID).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	insertScan := func(h string, shadow bool) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `
			INSERT INTO skill_security_scans (skill_id, collective_id, status, content_hash, is_shadow, completed_at)
			VALUES ($1, $2, 'clean', $3, $4, now()) RETURNING id::text`,
			sk.ID, collectiveID, h, shadow).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	insertScan(hash, true)
	if _, err := vs.MakeSkillLive(ctx, sk.ID, "", partnerID, "make live"); !errors.Is(err, errShieldNotClean) {
		t.Fatalf("make live with only a shadow scan: err = %v, want errShieldNotClean", err)
	}
	insertScan(hash, false)
	res, err := vs.MakeSkillLive(ctx, sk.ID, "", partnerID, "make live")
	if err != nil || res.LiveSeq != 2 {
		t.Fatalf("make live after a clean scan: %+v, %v", res, err)
	}
	// Rolling back to v1 needs v1's own clean scan.
	if _, err := vs.MakeSkillLive(ctx, sk.ID, v1, partnerID, "roll back"); !errors.Is(err, errShieldNotClean) {
		t.Fatalf("rollback to an unscanned v1: err = %v, want errShieldNotClean", err)
	}

	// A shadow candidate scanned with different evals from the ones the skill
	// keeps is not promoted: nothing is written and the caller re-fetches.
	ct3, iv3 := encrypt("v3 from upstream")
	scan := insertScan("hash-of-other-content", true)
	if _, err := pool.Exec(ctx, `
		UPDATE skill_external_imports SET candidate_state = 'resolved', drift_commit = 'c3',
		       candidate_frontmatter = $2, candidate_body_encrypted = $3, candidate_body_iv = $4,
		       shadow_scan_id = $5
		WHERE skill_id = $1`, sk.ID, `{"name":"`+name+`","description":"d"}`, ct3, iv3, scan); err != nil {
		t.Fatal(err)
	}
	if _, _, promoted, err := st.TryPromoteShadowCandidate(ctx, sk.ID); err != nil || promoted {
		t.Fatalf("mismatched candidate: promoted %v (%v), want a fallback", promoted, err)
	}
	if state, _ := vs.SkillVersionState(ctx, sk.ID); state.Unpublished || state.DraftSeq != 0 {
		t.Fatalf("a refused promotion left state %+v", state)
	}

	// Scanned content that matches the draft is promoted into a draft with the
	// scan attached; live stays on v2.
	if _, err := pool.Exec(ctx, `UPDATE skills SET evals_json = NULL WHERE id = $1`, sk.ID); err != nil {
		t.Fatal(err)
	}
	h3, err := skills.ContentHash([]byte("v3 from upstream"), []byte(`{"name":"`+name+`","description":"d"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE skill_security_scans SET content_hash = $2 WHERE id = $1`, scan, h3); err != nil {
		t.Fatal(err)
	}
	if _, _, promoted, err := st.TryPromoteShadowCandidate(ctx, sk.ID); err != nil || !promoted {
		t.Fatalf("matching candidate: promoted %v (%v), want promoted", promoted, err)
	}
	state, _ = vs.SkillVersionState(ctx, sk.ID)
	if _, liveSeq := liveOf(); !state.Unpublished || state.DraftSeq != 3 || liveSeq != 2 {
		t.Fatalf("after promotion: state %+v, live v%d; want a v3 draft beside live v2", state, liveSeq)
	}
	var attached string
	var shadow bool
	if err := pool.QueryRow(ctx, `
		SELECT coalesce(v.seq::text, ''), sc.is_shadow FROM skill_security_scans sc
		LEFT JOIN skill_versions v ON v.id = sc.skill_version_id WHERE sc.id = $1`, scan,
	).Scan(&attached, &shadow); err != nil {
		t.Fatal(err)
	}
	if attached != "3" || shadow {
		t.Errorf("promoted scan attached to v%q (shadow %v), want v3 and no longer shadow", attached, shadow)
	}
	if _, err := vs.MakeSkillLive(ctx, sk.ID, "", partnerID, "make live"); err != nil {
		t.Errorf("the promoted draft carries its clean scan, make live: %v", err)
	}

	// The verdict is the newest finished scan of the content, as the shield
	// shows it: v2 was scanned clean earlier, then re-scanned flagged. Rolling back to
	// a clean v1 and forward to v2 again must be refused.
	var v1hash string
	if err := pool.QueryRow(ctx, `SELECT content_hash FROM skill_versions WHERE id = $1`, v1).Scan(&v1hash); err != nil {
		t.Fatal(err)
	}
	insertScan(v1hash, false)
	if _, err := vs.MakeSkillLive(ctx, sk.ID, v1, partnerID, "roll back"); err != nil {
		t.Fatalf("rollback to a cleanly scanned v1: %v", err)
	}
	v2, _ := func() (string, error) {
		var id string
		err := pool.QueryRow(ctx, `SELECT id::text FROM skill_versions WHERE skill_id = $1 AND seq = 2`, sk.ID).Scan(&id)
		return id, err
	}()
	if _, err := pool.Exec(ctx, `
		INSERT INTO skill_security_scans (skill_id, collective_id, status, content_hash, is_shadow, completed_at)
		VALUES ($1, $2, 'flagged', $3, false, now() + interval '1 second')`,
		sk.ID, collectiveID, hash); err != nil {
		t.Fatal(err)
	}
	if _, err := vs.MakeSkillLive(ctx, sk.ID, v2, partnerID, "roll forward"); !errors.Is(err, errShieldNotClean) {
		t.Fatalf("make live after clean-then-flagged: err = %v, want errShieldNotClean", err)
	}
	if id, _ := liveOf(); id != v1 {
		t.Fatal("a refused make-live moved live")
	}
}
