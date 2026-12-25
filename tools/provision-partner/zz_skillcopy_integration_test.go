package main

// Throwaway integration check (ADR-0134): exercises ProvisionCollectiveWorkspace
// + CopyCollectiveSkills against the live dev DB to prove the decrypt→re-encrypt
// round-trip. Gated behind SKILLCOPY_IT=1 so it never runs in CI / make test.

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/skillversions"
)

func TestSkillCopyIntegration(t *testing.T) {
	if os.Getenv("SKILLCOPY_IT") != "1" {
		t.Skip("set SKILLCOPY_IT=1 to run the live-DB skill-copy check")
	}
	t.Setenv("COLLECTIVE_ROOT_KEY", "0000000000000000000000000000000000000000000000000000000000000000")
	ctx := context.Background()
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://collective:dev@localhost:5432/collective?sslmode=disable"
	}
	st, err := newStore(ctx, dbURL)
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	defer st.Close()

	rootKey, _ := loadRootKey()

	// 1. Resolve c0's collective workspace + a collective agent (concierge).
	var srcWsID, conciergeID string
	if err := st.pool.QueryRow(ctx, `SELECT id::text FROM workspaces WHERE collective_id=$1 AND slug=$2`,
		defaultCollectiveID, reservedCollectiveSlug).Scan(&srcWsID); err != nil {
		t.Fatalf("resolve c0 collective ws: %v", err)
	}
	if err := st.pool.QueryRow(ctx, `SELECT id::text FROM agents WHERE collective_id=$1 AND owner_scope='collective' AND name='concierge'`,
		defaultCollectiveID).Scan(&conciergeID); err != nil {
		t.Fatalf("resolve c0 concierge: %v", err)
	}

	// 2. Seed a plugin + encrypted skill into c0's collective workspace, linked to concierge.
	srcKey, err := st.getOrCreateWorkspaceKey(ctx, srcWsID, rootKey)
	if err != nil {
		t.Fatalf("src key: %v", err)
	}
	const body = "# IT Skill\n\nsecret body content for ADR-0134 round-trip.\n"
	ct, iv, err := aesGCMEncrypt(srcKey, []byte(body))
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	skillName := "it-skill-" + uuid.New().String()[:8]
	var pluginID, skillID string
	if err := st.pool.QueryRow(ctx, `
		INSERT INTO plugins (collective_id, workspace_id, name) VALUES ($1,$2,$3) RETURNING id::text`,
		defaultCollectiveID, srcWsID, "it-plugin-"+skillName).Scan(&pluginID); err != nil {
		t.Fatalf("insert plugin: %v", err)
	}
	// A skill is written with its first version (ADR-0186), as production does.
	tx, err := st.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if err := tx.QueryRow(ctx, `
		INSERT INTO skills (workspace_id, collective_id, name, body_encrypted, body_iv, frontmatter, live_version_id)
		VALUES ($1,$2,$3,$4,$5,'{"description":"it"}',$6) RETURNING id::text`,
		srcWsID, defaultCollectiveID, skillName, ct, iv, skillversions.NewID()).Scan(&skillID); err != nil {
		t.Fatalf("insert skill: %v", err)
	}
	if _, err := skillversions.SnapshotLive(ctx, tx, workspaceKey(srcKey), skillID, "", "seed"); err != nil {
		t.Fatalf("first version: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
	// Unpublished edits in the source: the copy must carry the live body only.
	dct0, div0, err := aesGCMEncrypt(srcKey, []byte("a draft that is not live"))
	if err != nil {
		t.Fatalf("encrypt draft: %v", err)
	}
	if _, err := st.pool.Exec(ctx, `UPDATE skills SET body_encrypted=$2, body_iv=$3 WHERE id=$1`, skillID, dct0, div0); err != nil {
		t.Fatalf("edit source skill: %v", err)
	}
	if _, err := st.pool.Exec(ctx, `INSERT INTO plugin_skills (collective_id, plugin_id, skill_id) VALUES ($1,$2,$3)`,
		defaultCollectiveID, pluginID, skillID); err != nil {
		t.Fatalf("link plugin_skill: %v", err)
	}
	if _, err := st.pool.Exec(ctx, `INSERT INTO agent_skills (collective_id, agent_id, skill_id, enabled) VALUES ($1,$2,$3,true)`,
		defaultCollectiveID, conciergeID, skillID); err != nil {
		t.Fatalf("link agent_skill: %v", err)
	}

	// 3. Provision a fresh test collective + its workspace + agents, then copy skills.
	testCID := uuid.New().String()
	if _, err := st.UpsertCollective(ctx, testCID, "it-"+skillName, "IT Collective", "it.example.com", ""); err != nil {
		t.Fatalf("upsert collective: %v", err)
	}
	destWsID, err := st.ProvisionCollectiveWorkspace(ctx, testCID)
	if err != nil {
		t.Fatalf("provision collective ws: %v", err)
	}
	if _, _, err := st.SeedCollectiveAgents(ctx, testCID); err != nil {
		t.Fatalf("seed agents: %v", err)
	}
	copied, skipped, err := st.CopyCollectiveSkills(ctx, testCID, destWsID)
	if err != nil {
		t.Fatalf("copy skills: %v", err)
	}
	if skipped {
		t.Fatalf("copy unexpectedly skipped")
	}
	if copied == 0 {
		t.Fatalf("copied 0 skills, want >=1")
	}

	// 4. Verify the copied skill in the dest workspace decrypts to the same body,
	//    under the DEST workspace key (re-keyed, not the source key).
	destKey, err := st.getOrCreateWorkspaceKey(ctx, destWsID, rootKey)
	if err != nil {
		t.Fatalf("dest key: %v", err)
	}
	var dct, div []byte
	if err := st.pool.QueryRow(ctx, `
		SELECT body_encrypted, body_iv FROM skills
		WHERE workspace_id=$1 AND name=$2`, destWsID, skillName).Scan(&dct, &div); err != nil {
		t.Fatalf("read dest skill: %v", err)
	}
	plain, err := aesGCMDecrypt(destKey, div, dct)
	if err != nil {
		t.Fatalf("decrypt dest skill with dest key: %v", err)
	}
	if string(plain) != body {
		t.Fatalf("round-trip body mismatch: got %q", string(plain))
	}
	// And the dest ciphertext must NOT be the source ciphertext (genuinely re-keyed).
	if string(dct) == string(ct) {
		t.Fatalf("dest ciphertext equals source — skill was NOT re-keyed")
	}
	// And the agent_skills link was recreated on the dest concierge.
	var linkN int
	if err := st.pool.QueryRow(ctx, `
		SELECT count(*) FROM agent_skills asl
		JOIN agents a ON a.id=asl.agent_id
		JOIN skills s ON s.id=asl.skill_id
		WHERE a.collective_id=$1 AND a.name='concierge' AND s.name=$2`,
		testCID, skillName).Scan(&linkN); err != nil {
		t.Fatalf("count dest links: %v", err)
	}
	if linkN != 1 {
		t.Fatalf("dest agent_skills links = %d, want 1", linkN)
	}

	// Cleanup the test collective + the c0 seed rows.
	_, _ = st.pool.Exec(ctx, `DELETE FROM agent_skills WHERE skill_id=$1`, skillID)
	_, _ = st.pool.Exec(ctx, `DELETE FROM plugins WHERE id=$1`, pluginID)
	_, _ = st.pool.Exec(ctx, `DELETE FROM agents WHERE collective_id=$1`, testCID)
	_, _ = st.pool.Exec(ctx, `DELETE FROM workspace_keys wk USING workspaces w WHERE wk.workspace_id=w.id AND w.collective_id=$1`, testCID)
	_, _ = st.pool.Exec(ctx, `DELETE FROM role_assignments WHERE scope_type='workspace' AND scope_id IN (SELECT id FROM workspaces WHERE collective_id=$1)`, testCID)
	_, _ = st.pool.Exec(ctx, `DELETE FROM workspaces WHERE collective_id=$1`, testCID)
	_, _ = st.pool.Exec(ctx, `DELETE FROM collectives WHERE id=$1`, testCID)
	t.Logf("OK: re-keyed %d skill(s); dest body matched, ciphertext differs, agent link recreated", copied)
}
