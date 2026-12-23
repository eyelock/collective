package main

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/skills"
)

type staticLLMKeys struct{}

func (staticLLMKeys) GetOrCreateWorkspaceKey(context.Context, uuid.UUID) ([]byte, error) {
	return []byte("0123456789abcdef0123456789abcdef"), nil
}

// Live-Postgres test of the member's own model key. Opt-in: needs a migrated,
// seeded database in DEMO_SEED_DSN.
func TestLLMKeyAtScope_DeactivatedMember(t *testing.T) {
	dsn := os.Getenv("DEMO_SEED_DSN")
	if dsn == "" {
		t.Skip("DEMO_SEED_DSN not set — skipping live-DB test")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)

	var collectiveID, workspaceID, partnerID string
	if err := pool.QueryRow(ctx, `
		SELECT c.id::text, w.id::text FROM collectives c JOIN workspaces w ON w.collective_id = c.id
		WHERE c.slug = 'c0' LIMIT 1`).Scan(&collectiveID, &workspaceID); err != nil {
		t.Fatalf("find workspace: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO partners (collective_id, username, display_name)
		VALUES ($1, 'llmkey-deactivated', 'Deactivated') RETURNING id::text`,
		collectiveID).Scan(&partnerID); err != nil {
		t.Fatalf("insert partner: %v", err)
	}
	// The seed connects no OpenAI integration, so both rows are ours.
	const vendor = "openai"
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM integrations WHERE display_name LIKE 'db-test-llm-%'`,
			`DELETE FROM partners WHERE username = 'llmkey-deactivated'`,
		} {
			if _, err := pool.Exec(ctx, q); err != nil {
				t.Errorf("cleanup: %v", err)
			}
		}
	})

	insert := func(scope string, partner, workspace any, keyID, apiKey string) {
		t.Helper()
		plain, _ := json.Marshal(map[string]string{llmAPIKeyField: apiKey})
		ct, iv, err := skills.Encrypt(ctx, uuid.MustParse(keyID), plain, staticLLMKeys{})
		if err != nil {
			t.Fatalf("encrypt: %v", err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO integrations (collective_id, owner_scope, partner_id, workspace_id, kind,
			  enabled_spines, display_name, credentials_encrypted, credentials_iv)
			VALUES ($1, $2, $3, $4, $5, '{}', $6, $7, $8)`,
			collectiveID, scope, partner, workspace, vendor, "db-test-llm-"+scope, ct, iv); err != nil {
			t.Fatalf("insert %s integration: %v", scope, err)
		}
	}
	insert("partner", partnerID, workspaceID, workspaceID, "own-key")
	insert("collective", nil, nil, collectiveID, "collective-key")

	store := pgxLLMDispatchStore{pool: pool, keyStore: staticLLMKeys{}}
	for _, step := range []struct {
		name, deactivatedAt string
		own                 bool
	}{
		{"active", "NULL", true},
		{"deactivated", "now()", false},
		{"reactivated", "NULL", true},
	} {
		if _, err := pool.Exec(ctx, `UPDATE partners SET deactivated_at=`+step.deactivatedAt+` WHERE id=$1`, partnerID); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		key, found, err := store.llmKeyAtScope(ctx, collectiveID, vendor, "partner", partnerID)
		if err != nil || found != step.own || (step.own && key != "own-key") {
			t.Errorf("%s: member key = (%q, %v, %v), want found %v", step.name, key, found, err, step.own)
		}
		key, found, err = store.llmKeyAtScope(ctx, collectiveID, vendor, "collective", "")
		if err != nil || !found || key != "collective-key" {
			t.Errorf("%s: collective key = (%q, %v, %v)", step.name, key, found, err)
		}
	}
}
