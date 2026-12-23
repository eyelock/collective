package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// plainKeys stores and returns credentials as they are.
type plainKeys struct{}

func (plainKeys) Encrypt(_ context.Context, _ string, p []byte) ([]byte, []byte, error) {
	return p, []byte{0}, nil
}
func (plainKeys) Decrypt(_ context.Context, _ string, ct, _ []byte) ([]byte, error) { return ct, nil }

// Live-Postgres test of the two store credential queries. Opt-in: needs a
// migrated, seeded database in DEMO_SEED_DSN.
func TestPgxStoreStoreCreds_DeactivatedOwner(t *testing.T) {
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
		VALUES ($1, 'storecreds-deactivated', 'Deactivated') RETURNING id::text`,
		collectiveID).Scan(&partnerID); err != nil {
		t.Fatalf("insert partner: %v", err)
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM stores WHERE name LIKE 'db-test-creds-%'`,
			`DELETE FROM integrations WHERE display_name LIKE 'db-test-creds-%'`,
			`DELETE FROM partners WHERE username = 'storecreds-deactivated'`,
		} {
			if _, err := pool.Exec(ctx, q); err != nil {
				t.Errorf("cleanup: %v", err)
			}
		}
	})

	store := func(backend, scope string, partner, workspace any) string {
		t.Helper()
		name := "db-test-creds-" + backend + "-" + scope
		var integrationID, storeID string
		kind := strings.TrimSuffix(backend, "-repo")
		if err := pool.QueryRow(ctx, `
			INSERT INTO integrations (collective_id, owner_scope, partner_id, workspace_id, kind,
			  enabled_spines, display_name, credentials_encrypted, credentials_iv)
			VALUES ($1, $2, $3, $4, $5, '{store}', $6, $7, '\x00') RETURNING id::text`,
			collectiveID, scope, partner, workspace, kind, name,
			[]byte(`{"token":"t","access_key":"a","secret_key":"s"}`)).Scan(&integrationID); err != nil {
			t.Fatalf("insert integration %s: %v", name, err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO stores (collective_id, workspace_id, backend, name, partner_integration_id, repo, created_by)
			VALUES ($1, $2, $3, $4, $5, 'o/r', $6) RETURNING id::text`,
			collectiveID, workspaceID, backend, name, integrationID, partnerID).Scan(&storeID); err != nil {
			t.Fatalf("insert store %s: %v", name, err)
		}
		return storeID
	}
	ownGithub := store("github-repo", "partner", partnerID, workspaceID)
	ownS3 := store("s3", "partner", partnerID, workspaceID)
	sharedGithub := store("github-repo", "collective", nil, nil)
	sharedS3 := store("s3", "collective", nil, nil)

	s := pgxStoreStore{pool: pool}
	for _, step := range []struct {
		name, deactivatedAt string
		usable              bool
	}{
		{"active", "NULL", true},
		{"deactivated", "now()", false},
		{"reactivated", "NULL", true},
	} {
		if _, err := pool.Exec(ctx, `UPDATE partners SET deactivated_at=`+step.deactivatedAt+` WHERE id=$1`, partnerID); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		_, _, ghErr := s.GithubRepoCreds(ctx, collectiveID, ownGithub, workspaceID, plainKeys{})
		_, s3Err := s.S3Creds(ctx, collectiveID, ownS3, workspaceID, plainKeys{})
		for backend, err := range map[string]error{"github-repo": ghErr, "s3": s3Err} {
			if step.usable && err != nil || !step.usable && !errors.Is(err, pgx.ErrNoRows) {
				t.Errorf("%s: member's %s creds err = %v", step.name, backend, err)
			}
		}
		if _, _, err := s.GithubRepoCreds(ctx, collectiveID, sharedGithub, workspaceID, plainKeys{}); err != nil {
			t.Errorf("%s: collective github creds: %v", step.name, err)
		}
		if _, err := s.S3Creds(ctx, collectiveID, sharedS3, workspaceID, plainKeys{}); err != nil {
			t.Errorf("%s: collective s3 creds: %v", step.name, err)
		}
	}
}
