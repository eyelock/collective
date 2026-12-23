package main

// Throwaway integration check (ADR-0134 follow-on): proves the starter fixtures
// seeded into c0's __collective__ workspace decrypt under the workspace key and
// that the agent_skills links resolve. Gated behind SEEDFIX_IT=1 so it never
// runs in CI / make test. Run after `make seed-collective-fixtures`.

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestSeedFixturesIntegration(t *testing.T) {
	if os.Getenv("SEEDFIX_IT") != "1" {
		t.Skip("set SEEDFIX_IT=1 to run the live-DB seed-fixtures check")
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

	// Resolve c0's collective workspace + its key.
	var wsID string
	if err := st.pool.QueryRow(ctx, `SELECT id::text FROM workspaces WHERE collective_id=$1 AND slug=$2`,
		defaultCollectiveID, reservedCollectiveSlug).Scan(&wsID); err != nil {
		t.Fatalf("resolve __collective__: %v", err)
	}
	wsKey, err := st.getOrCreateWorkspaceKey(ctx, wsID, rootKey)
	if err != nil {
		t.Fatalf("workspace key: %v", err)
	}

	// Every seeded starter skill must decrypt to EXACTLY its source SKILL.md body —
	// proving the seed round-trips through the workspace-key encryption with no drift.
	// Derived from the repo via the seeder's own parser, so it can never go stale.
	repoRoot, err := resolveRepoRoot("")
	if err != nil {
		t.Fatalf("repo root: %v", err)
	}
	srcSkills, err := parsePluginSkills(filepath.Join(repoRoot, ".agents/plugins/collective-starter/skills"))
	if err != nil {
		t.Fatalf("parse starter skills: %v", err)
	}
	concept, err := parseSkillDir(filepath.Join(repoRoot, ".agents/plugins/collective-foundations/skills/collective-concepts"))
	if err != nil {
		t.Fatalf("parse collective-concepts: %v", err)
	}
	for _, src := range append(srcSkills, concept) {
		var ct, iv []byte
		if err := st.pool.QueryRow(ctx,
			`SELECT body_encrypted, body_iv FROM skills WHERE workspace_id=$1 AND name=$2`,
			wsID, src.Name).Scan(&ct, &iv); err != nil {
			t.Fatalf("read skill %s: %v", src.Name, err)
		}
		plain, err := aesGCMDecrypt(wsKey, iv, ct)
		if err != nil {
			t.Fatalf("decrypt skill %s under workspace key: %v", src.Name, err)
		}
		if string(plain) != src.Body {
			t.Fatalf("skill %s did not round-trip: decrypted != source SKILL.md\n got: %.80q\nwant: %.80q",
				src.Name, string(plain), src.Body)
		}
	}

	// Each starter agent must be collective-owned in the workspace, collective=full,
	// and carry its expected skill links.
	wantLinks := map[string][]string{
		"pick-me-some-music": {"collectives-music-taste", "collectives-voice-and-tone"},
		"the-fixer":          {"collectives-helping-method", "collectives-voice-and-tone"},
		"say-it-better":      {"collectives-voice-and-tone"},
		"foundation-first":   {"collectives-engineering-philosophy", "collectives-helping-method", "collectives-voice-and-tone"},
		"start-here":         {"collective-concepts", "collectives-voice-and-tone"},
	}
	for agent, skills := range wantLinks {
		var scope, aclLevel string
		if err := st.pool.QueryRow(ctx, `
			SELECT a.owner_scope, COALESCE(aa.level,'(none)')
			FROM agents a
			LEFT JOIN agent_acls aa ON aa.agent_id=a.id AND aa.subject='collective'
			WHERE a.workspace_id=$1 AND a.name=$2 AND a.owner_scope='collective'
		`, wsID, agent).Scan(&scope, &aclLevel); err != nil {
			t.Fatalf("read agent %s: %v", agent, err)
		}
		if aclLevel != "full" {
			t.Fatalf("agent %s collective ACL = %q, want full", agent, aclLevel)
		}
		for _, sn := range skills {
			var n int
			if err := st.pool.QueryRow(ctx, `
				SELECT count(*) FROM agent_skills asl
				JOIN agents a ON a.id=asl.agent_id
				JOIN skills s ON s.id=asl.skill_id
				WHERE a.workspace_id=$1 AND a.name=$2 AND s.name=$3 AND asl.enabled
			`, wsID, agent, sn).Scan(&n); err != nil {
				t.Fatalf("count link %s->%s: %v", agent, sn, err)
			}
			if n != 1 {
				t.Fatalf("agent %s missing enabled skill link to %s (got %d)", agent, sn, n)
			}
		}
	}
	t.Logf("OK: 5 skills round-trip under the workspace key; 5 agents collective=full with correct skill links")
}
