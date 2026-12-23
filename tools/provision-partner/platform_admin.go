package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"
)

// platformAdminStore is the slice of store this mode consumes, so tests can
// fake the database.
type platformAdminStore interface {
	GrantPlatformModelAdmin(ctx context.Context, slug, username string) (bool, error)
	Close()
}

// openPlatformAdminStore is swapped by tests to inject a fake.
var openPlatformAdminStore = func(ctx context.Context, databaseURL string) (platformAdminStore, error) {
	return newStore(ctx, databaseURL)
}

// runPlatformAdmin grants the platform model-admin role (ADR-0150) to one
// existing Partner. No migration grants the role and the in-app grant needs a
// current holder, so the first grant is this explicit operator command —
// direct SQL, like the first collective.admin in direct mode.
func runPlatformAdmin(ctx context.Context, args []string) error {
	cfg := loadConfig()
	fs := flag.NewFlagSet("platform-admin", flag.ContinueOnError)
	username := fs.String("username", "", "username of the existing Partner to grant")
	slug := fs.String("collective-slug", "", "slug of the collective that Partner belongs to")
	dbFlag := fs.String("database-url", cfg.databaseURL, "Postgres DATABASE_URL")
	if err := fs.Parse(args); err != nil {
		return err
	}
	uname, collective := strings.TrimSpace(*username), strings.TrimSpace(*slug)
	if uname == "" || collective == "" {
		return errors.New("--username and --collective-slug are both required")
	}
	st, err := openPlatformAdminStore(ctx, *dbFlag)
	if err != nil {
		return err
	}
	defer st.Close()
	granted, err := st.GrantPlatformModelAdmin(ctx, collective, uname)
	if err != nil {
		return err
	}
	if !granted {
		fmt.Printf("✓ %s in %s is already a platform model admin\n", uname, collective)
		return nil
	}
	fmt.Printf("✓ %s in %s is now a platform model admin\n", uname, collective)
	return nil
}
