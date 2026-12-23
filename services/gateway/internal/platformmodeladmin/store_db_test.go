package platformmodeladmin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// Live-Postgres test of the gate against the real store. Opt-in: needs a
// migrated database in DEMO_SEED_DSN.
func TestRequireAdmin_SameUsernameInAnotherCollectiveIsRefused(t *testing.T) {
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
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("exec %s: %v", q, err)
		}
	}

	// kai in c0 holds the role. A second collective has its own kai.
	var otherID, otherKai string
	cleanup := func() {
		exec(`DELETE FROM partners WHERE collective_id IN (SELECT id FROM collectives WHERE slug='pma-other')`)
		exec(`DELETE FROM collectives WHERE slug='pma-other'`)
	}
	cleanup()
	t.Cleanup(cleanup)
	if err := pool.QueryRow(ctx, `INSERT INTO collectives (slug, name, hostname) VALUES ('pma-other','Other','pma-other.test') RETURNING id::text`).Scan(&otherID); err != nil {
		t.Fatalf("insert collective: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO partners (collective_id, username, display_name) VALUES ($1,'kai','Kai') RETURNING id::text`, otherID).Scan(&otherKai); err != nil {
		t.Fatalf("insert partner: %v", err)
	}

	var c0Kai string
	if err := pool.QueryRow(ctx, `SELECT p.id::text FROM partners p JOIN collectives c ON c.id = p.collective_id WHERE c.slug='c0' AND p.username='kai'`).Scan(&c0Kai); err != nil {
		t.Fatalf("find kai in c0: %v", err)
	}
	store := PgxStore{Pool: pool}
	account, found, err := store.FindAccount(ctx, "c0", "kai")
	if err != nil || !found {
		t.Fatalf("find account: found=%v err=%v", found, err)
	}
	// Leave the database as it was: remove the grant only if this test made it.
	held, err := store.IsPlatformModelAdmin(ctx, "c0", c0Kai)
	if err != nil {
		t.Fatalf("check grant: %v", err)
	}
	if !held {
		if err := store.GrantPlatformModelAdmin(ctx, account.CollectiveID, c0Kai, "test"); err != nil {
			t.Fatalf("grant: %v", err)
		}
		t.Cleanup(func() {
			exec(`DELETE FROM platform_model_admins WHERE partner_id=$1`, c0Kai)
		})
	}

	d := depsFor(store)
	list := func(partnerID, slug string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/v1/platform/model-admins", nil)
		r = r.WithContext(authctx.WithIdentity(r.Context(), partnerID, slug, "", "kai"))
		rec := httptest.NewRecorder()
		d.HandleListPlatformModelAdmins(rec, r)
		return rec
	}
	if rec := list(c0Kai, "c0"); rec.Code != http.StatusOK {
		t.Fatalf("granted account: status = %d, want 200, body=%s", rec.Code, rec.Body.String())
	}
	if rec := list(otherKai, "pma-other"); rec.Code != http.StatusForbidden {
		t.Fatalf("other collective's kai: status = %d, want 403, body=%s", rec.Code, rec.Body.String())
	}
}

// A deactivated account keeps its grant but does not hold the role; reactivation
// brings it back. Opt-in like the test above.
func TestIsPlatformModelAdmin_DeactivatedAccount(t *testing.T) {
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

	var collectiveID, partnerID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO partners (collective_id, username, display_name)
		SELECT id, 'pma-deactivated', 'Deactivated' FROM collectives WHERE slug='c0'
		RETURNING collective_id::text, id::text`).Scan(&collectiveID, &partnerID); err != nil {
		t.Fatalf("insert partner: %v", err)
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM platform_model_admins WHERE partner_id=$1`,
			`DELETE FROM partners WHERE id=$1`,
		} {
			if _, err := pool.Exec(ctx, q, partnerID); err != nil {
				t.Errorf("cleanup: %v", err)
			}
		}
	})
	store := PgxStore{Pool: pool}
	if err := store.GrantPlatformModelAdmin(ctx, collectiveID, partnerID, "test"); err != nil {
		t.Fatalf("grant: %v", err)
	}

	for _, step := range []struct {
		name, deactivatedAt string
		want                bool
	}{
		{"active", "NULL", true},
		{"deactivated", "now()", false},
		{"reactivated", "NULL", true},
	} {
		if _, err := pool.Exec(ctx, `UPDATE partners SET deactivated_at=`+step.deactivatedAt+` WHERE id=$1`, partnerID); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		got, err := store.IsPlatformModelAdmin(ctx, "c0", partnerID)
		if err != nil || got != step.want {
			t.Errorf("%s: IsPlatformModelAdmin = (%v, %v), want %v", step.name, got, err, step.want)
		}
	}
}
