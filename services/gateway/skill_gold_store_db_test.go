package main

import (
	"context"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Live-Postgres test of who may change what an enrollment spends (ADR-0146 §6).
// Opt-in: needs a migrated database in DEMO_SEED_DSN.
func TestPgxGoldStore_OnlyTheEnrollerRaises(t *testing.T) {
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
	stamp := strconv.FormatInt(time.Now().UnixNano(), 36)
	one := func(q string, args ...any) string {
		t.Helper()
		var v string
		if err := pool.QueryRow(ctx, q, args...).Scan(&v); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return v
	}
	cid := one(`INSERT INTO collectives (slug, name) VALUES ($1, $1) RETURNING id::text`, "db-gold-"+stamp)
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM skills WHERE collective_id = $1`,
			`DELETE FROM role_assignments WHERE collective_id = $1`,
			`DELETE FROM workspaces WHERE collective_id = $1`,
			`DELETE FROM partners WHERE collective_id = $1`,
			`DELETE FROM collectives WHERE id = $1`,
		} {
			if _, err := pool.Exec(ctx, q, cid); err != nil {
				t.Errorf("tidy up: %s: %v", q, err)
			}
		}
	})
	member := func(name string) string {
		return one(`INSERT INTO partners (collective_id, username, display_name)
			VALUES ($1, $2, $2) RETURNING id::text`, cid, name+"-"+stamp)
	}
	enroller, other := member("enroller"), member("other")
	ws := one(`INSERT INTO workspaces (collective_id, slug, display_name)
		VALUES ($1, $2, $2) RETURNING id::text`, cid, "db-gold-"+stamp)
	skillID := one(`WITH s AS (
		INSERT INTO skills (collective_id, workspace_id, name, body_encrypted, body_iv, import_status, live_version_id)
		VALUES ($1, $2, 'gold', 'x', 'x', 'native', gen_random_uuid()) RETURNING id, live_version_id)
		INSERT INTO skill_versions (id, skill_id, collective_id, seq, name, body_encrypted, body_iv, content_hash)
		SELECT live_version_id, id, $1, 1, 'gold', 'x', 'x', 'x' FROM s RETURNING skill_id::text`, cid, ws)

	store := pgxGoldStore{pool: pool}
	targets := []goldTargetInput{{Vendor: "anthropic", Model: "one"}}
	if err := store.Enroll(ctx, skillID, cid, enroller, 7, 500, targets); err != nil {
		t.Fatalf("enroll: %v", err)
	}
	state := func() (goldEnrollment, int) {
		t.Helper()
		e, got, found, err := store.GetEnrollment(ctx, skillID, cid)
		if err != nil || !found {
			t.Fatalf("read: found=%v err=%v", found, err)
		}
		return e, len(got)
	}
	patch := func(raiser string, p goldPatchRequest) error {
		return store.PatchEnrollment(ctx, skillID, cid, p, raiser)
	}
	yes, no := true, false
	num := func(n int) *int { return &n }

	// A second enroll by another member changes nothing, targets included.
	err = store.Enroll(ctx, skillID, cid, other, 1, 9000, []goldTargetInput{{Vendor: "openai", Model: "two"}})
	if !errors.Is(err, errGoldNotEnroller) {
		t.Fatalf("second enroll: %v, want errGoldNotEnroller", err)
	}
	if _, err := store.AddTarget(ctx, skillID, cid, "openai", "two", other); err == nil {
		t.Error("another member added a target")
	}
	for name, p := range map[string]goldPatchRequest{
		"higher cap":      {SpendCapCents: num(501)},
		"shorter cadence": {CadenceDays: num(6)},
		"mixed":           {Paused: &yes, SpendCapCents: num(900)},
	} {
		if err := patch(other, p); !errors.Is(err, errGoldNotEnroller) {
			t.Errorf("%s: %v, want errGoldNotEnroller", name, err)
		}
		if err := patch("", p); !errors.Is(err, errGoldNotEnroller) {
			t.Errorf("%s with no raiser: %v, want errGoldNotEnroller", name, err)
		}
	}
	if e, n := state(); e.SpendCapCents != 500 || e.CadenceDays != 7 || e.Paused || n != 1 {
		t.Fatalf("after refusals: %+v with %d targets", e, n)
	}

	// Reducing and stopping are open; resuming is not.
	if err := patch("", goldPatchRequest{Paused: &no, CadenceDays: num(14), SpendCapCents: num(100)}); err != nil {
		t.Fatalf("reduce: %v", err)
	}
	if err := patch("", goldPatchRequest{Paused: &yes}); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if err := patch(other, goldPatchRequest{Paused: &no}); !errors.Is(err, errGoldNotEnroller) {
		t.Errorf("unpause by another: %v, want errGoldNotEnroller", err)
	}
	if e, _ := state(); e.SpendCapCents != 100 || e.CadenceDays != 14 || !e.Paused {
		t.Fatalf("after reductions: %+v", e)
	}

	// The enroller raises, resumes and adds.
	if err := patch(enroller, goldPatchRequest{Paused: &no, CadenceDays: num(1), SpendCapCents: num(900)}); err != nil {
		t.Fatalf("enroller patch: %v", err)
	}
	if _, err := store.AddTarget(ctx, skillID, cid, "openai", "two", enroller); err != nil {
		t.Fatalf("enroller add: %v", err)
	}
	if err := store.Enroll(ctx, skillID, cid, enroller, 3, 700, targets); err != nil {
		t.Fatalf("enroller re-enroll: %v", err)
	}
	if e, n := state(); e.SpendCapCents != 700 || e.CadenceDays != 3 || e.Paused || n != 2 {
		t.Fatalf("after the enroller: %+v with %d targets", e, n)
	}

	// The permission the sweep asks for goes with the role, and with the member.
	role := one(`SELECT ra.id::text FROM roles ra JOIN role_permissions rp ON rp.role_id = ra.id
		JOIN permissions p ON p.id = rp.permission_id
		WHERE p.slug = 'skill:write' AND ra.collective_id IS NULL LIMIT 1`)
	if _, err := pool.Exec(ctx, `INSERT INTO role_assignments (collective_id, partner_id, role_id, scope_type, scope_id)
		VALUES ($1, $2, $3, 'workspace', $4)`, cid, enroller, role, ws); err != nil {
		t.Fatalf("assign: %v", err)
	}
	may := func(who string) bool {
		t.Helper()
		ok, err := store.HasPermission(ctx, cid, who, "skill:write", "workspace", ws)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !may(enroller) || may(other) {
		t.Fatalf("may write: enroller %v, other %v", may(enroller), may(other))
	}
	if _, err := pool.Exec(ctx, `UPDATE partners SET deactivated_at = now() WHERE id = $1`, enroller); err != nil {
		t.Fatalf("deactivate: %v", err)
	}
	if may(enroller) {
		t.Error("a deactivated member still has the permission")
	}
}
