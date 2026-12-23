package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestRunPlatformAdmin_RequiresBothFlags(t *testing.T) {
	for _, args := range [][]string{{}, {"--username", "kai"}, {"--collective-slug", "c0"}} {
		err := runPlatformAdmin(context.Background(), args)
		if err == nil || !strings.Contains(err.Error(), "required") {
			t.Errorf("args %v: err = %v, want both flags required", args, err)
		}
	}
}

type fakeAdminStore struct {
	granted bool
	err     error
	got     *[2]string
}

func (f fakeAdminStore) GrantPlatformModelAdmin(_ context.Context, slug, username string) (bool, error) {
	if f.got != nil {
		*f.got = [2]string{slug, username}
	}
	return f.granted, f.err
}
func (fakeAdminStore) Close() {}

func TestRunPlatformAdmin_PassesTheNamedAccount(t *testing.T) {
	saved := openPlatformAdminStore
	t.Cleanup(func() { openPlatformAdminStore = saved })
	boom := errors.New("boom")
	for _, tc := range []struct {
		name  string
		store fakeAdminStore
		open  error
		want  error
	}{
		{name: "granted", store: fakeAdminStore{granted: true}},
		{name: "already held", store: fakeAdminStore{}},
		{name: "grant fails", store: fakeAdminStore{err: boom}, want: boom},
		{name: "no database", open: boom, want: boom},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got [2]string
			tc.store.got = &got
			openPlatformAdminStore = func(context.Context, string) (platformAdminStore, error) {
				return tc.store, tc.open
			}
			err := runPlatformAdmin(context.Background(), []string{"--collective-slug", " c1 ", "--username", "dana"})
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if tc.open == nil && got != [2]string{"c1", "dana"} {
				t.Errorf("granted %v, want c1/dana", got)
			}
		})
	}
}

// Opt-in: needs a migrated database in DEMO_SEED_DSN. Leaves kai@c0 as it
// found it.
func TestRunPlatformAdmin_GrantsOneNamedAccount(t *testing.T) {
	dsn := os.Getenv("DEMO_SEED_DSN")
	if dsn == "" {
		t.Skip("DEMO_SEED_DSN not set — skipping live-DB test")
	}
	ctx := context.Background()
	st, err := newStore(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(st.Close)
	const held = `
		SELECT count(*) FROM platform_model_admins a
		JOIN partners p ON p.id = a.partner_id
		JOIN collectives c ON c.id = a.collective_id
		WHERE c.slug = 'c0' AND p.username = 'noor'`
	const remove = `DELETE FROM platform_model_admins a USING partners p
		WHERE p.id = a.partner_id AND p.username = 'noor'`
	if _, err := st.pool.Exec(ctx, remove); err != nil {
		t.Fatalf("reset: %v", err)
	}
	t.Cleanup(func() { _, _ = st.pool.Exec(ctx, remove) })

	args := []string{"--collective-slug", "c0", "--username", "noor", "--database-url", dsn}
	for i := range 2 { // the second run is a no-op
		if err := runPlatformAdmin(ctx, args); err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
	}
	var n int
	if err := st.pool.QueryRow(ctx, held).Scan(&n); err != nil || n != 1 {
		t.Fatalf("grants = %d (err %v), want 1", n, err)
	}

	args[3] = "nobody-here"
	if err := runPlatformAdmin(ctx, args); err == nil {
		t.Fatal("unknown partner: want an error")
	}
}
