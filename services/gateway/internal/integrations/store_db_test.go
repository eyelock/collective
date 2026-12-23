package integrations

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type staticKeys struct{}

func (staticKeys) GetOrCreateWorkspaceKey(context.Context, uuid.UUID) ([]byte, error) {
	return []byte("0123456789abcdef0123456789abcdef"), nil
}

// Live-Postgres test of the four credential queries. Opt-in: needs a migrated,
// seeded database in DEMO_SEED_DSN.
func TestPgxStore_DeactivatedOwnerCredentials(t *testing.T) {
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
		VALUES ($1, 'integrations-deactivated', 'Deactivated') RETURNING id::text`,
		collectiveID).Scan(&partnerID); err != nil {
		t.Fatalf("insert partner: %v", err)
	}
	var ids []string
	t.Cleanup(func() {
		for _, id := range ids {
			if _, err := pool.Exec(ctx, `DELETE FROM integrations WHERE id = $1::uuid`, id); err != nil {
				t.Errorf("cleanup: %v", err)
			}
		}
		if _, err := pool.Exec(ctx, `DELETE FROM partners WHERE id = $1`, partnerID); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})

	store := PgxStore{Pool: pool, KeyStore: staticKeys{}}
	create := func(scope, name string) string {
		t.Helper()
		p := CreatePartnerIntegrationParams{
			OwnerScope: scope, CollectiveID: collectiveID, Kind: "ical",
			EnabledSpines: []string{"schedule"}, DisplayName: name,
			Credentials: map[string]string{"url": "https://example.test/" + name},
		}
		if scope == OwnerScopePartner {
			p.PartnerID, p.WorkspaceID = partnerID, uuid.MustParse(workspaceID)
		}
		id, err := store.CreatePartnerIntegration(ctx, p)
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		ids = append(ids, id)
		return id
	}
	personal := create(OwnerScopePartner, "db-test-personal")
	shared := create(OwnerScopeCollective, "db-test-shared")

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

		_, err := store.GetPartnerIntegrationCreds(ctx, personal)
		if step.usable && err != nil || !step.usable && !errors.Is(err, ErrOwnerDeactivated) {
			t.Errorf("%s: personal creds err = %v", step.name, err)
		}
		if _, err := store.GetPartnerIntegrationCreds(ctx, shared); err != nil {
			t.Errorf("%s: collective creds err = %v", step.name, err)
		}

		inbound, err := store.ListCredentialsForKindSpine(ctx, collectiveID, "ical", "schedule")
		if err != nil {
			t.Fatalf("%s: list for spine: %v", step.name, err)
		}
		var got []string
		for _, c := range inbound {
			got = append(got, c.ID)
		}
		if slices.Contains(got, personal) != step.usable || !slices.Contains(got, shared) {
			t.Errorf("%s: list for spine = %v, personal wanted %v and the collective one always", step.name, got, step.usable)
		}

		polled, err := store.ListCalendarIntegrationsForPolling(ctx)
		if err != nil {
			t.Fatalf("%s: list for polling: %v", step.name, err)
		}
		if in := slices.ContainsFunc(polled, func(r CalendarIntegrationRow) bool { return r.ID == personal }); in != step.usable {
			t.Errorf("%s: polled = %v, want %v", step.name, in, step.usable)
		}

		has, err := store.HasLiveCalendarIntegration(ctx, collectiveID, partnerID)
		if err != nil || has != step.usable {
			t.Errorf("%s: HasLiveCalendarIntegration = (%v, %v), want %v", step.name, has, err, step.usable)
		}
	}
}
