package platformmodeladmin

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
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

// The only active holder cannot be revoked while a deactivated one is counted
// among the grants; the deactivated one's grant can be. Opt-in like the tests
// above, and needs a database where no other account holds the role.
func TestRevokePlatformModelAdmin_KeepsOneActiveHolder(t *testing.T) {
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
	store := PgxStore{Pool: pool}

	// Set every existing grant's account aside for the length of the test.
	var others []string
	if err := pool.QueryRow(ctx, `
		WITH set_aside AS (
			UPDATE partners p SET deactivated_at = now()
			FROM platform_model_admins a
			WHERE p.id = a.partner_id AND p.deactivated_at IS NULL
			RETURNING p.id::text AS id)
		SELECT COALESCE(array_agg(id), '{}') FROM set_aside`).Scan(&others); err != nil {
		t.Fatalf("set aside: %v", err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, `UPDATE partners SET deactivated_at = NULL WHERE id::text = ANY($1)`, others); err != nil {
			t.Errorf("restore: %v", err)
		}
	})

	var collectiveID string
	ids := map[string]string{}
	for _, name := range []string{"pma-active", "pma-gone"} {
		var id string
		if err := pool.QueryRow(ctx, `
			INSERT INTO partners (collective_id, username, display_name)
			SELECT id, $1, $1 FROM collectives WHERE slug='c0'
			RETURNING collective_id::text, id::text`, name).Scan(&collectiveID, &id); err != nil {
			t.Fatalf("insert %s: %v", name, err)
		}
		ids[name] = id
		t.Cleanup(func() {
			if _, err := pool.Exec(ctx, `DELETE FROM partners WHERE id=$1`, id); err != nil {
				t.Errorf("cleanup: %v", err)
			}
		})
		if err := store.GrantPlatformModelAdmin(ctx, collectiveID, id, "test"); err != nil {
			t.Fatalf("grant %s: %v", name, err)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE partners SET deactivated_at = now() WHERE id=$1`, ids["pma-gone"]); err != nil {
		t.Fatalf("deactivate: %v", err)
	}

	if err := store.RevokePlatformModelAdmin(ctx, collectiveID, strings.ToUpper(ids["pma-active"])); !errors.Is(err, ErrLastActiveAdmin) {
		t.Fatalf("revoke the only active holder: err = %v, want ErrLastActiveAdmin", err)
	}
	if err := store.RevokePlatformModelAdmin(ctx, collectiveID, ids["pma-gone"]); err != nil {
		t.Fatalf("revoke a deactivated holder: %v", err)
	}
	admins, err := store.ListPlatformModelAdmins(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	for _, a := range admins {
		if a.PartnerID == ids["pma-gone"] {
			t.Error("the deactivated holder's grant is still listed")
		}
		if a.PartnerID == ids["pma-active"] && a.DeactivatedAt != nil {
			t.Error("the active holder is listed as deactivated")
		}
	}
}
