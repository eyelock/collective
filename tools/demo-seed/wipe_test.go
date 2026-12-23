package main

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestIsFKViolation(t *testing.T) {
	t.Run("foreign_key_violation code → true", func(t *testing.T) {
		err := fmt.Errorf("wrap: %w", &pgconn.PgError{Code: "23503"})
		if !isFKViolation(err) {
			t.Errorf("expected true for code 23503")
		}
	})
	t.Run("other pg error code → false", func(t *testing.T) {
		err := &pgconn.PgError{Code: "23505"} // unique_violation
		if isFKViolation(err) {
			t.Errorf("expected false for code 23505")
		}
	})
	t.Run("non-pg error → false", func(t *testing.T) {
		if isFKViolation(errors.New("boom")) {
			t.Errorf("expected false for a non-pg error")
		}
	})
}

// wipePreserveTables must never include a table demo-seed's narrative writes
// to, or a reseed would silently leave stale rows behind — and must always
// include the identity/integration/relationship scaffolding a reseed must
// never touch. network_membership moved from mustWipe to mustPreserve: it's
// only ever created inside the invitation-accept transaction alongside a
// brand-new partners row, with no endpoint to attach an edge to an existing
// partner — wiping it left minted Associates' identity intact but their edge
// gone, and mintAssociate's identity-only idempotency check couldn't tell,
// so every Associate silently read as a bare Partner after a wipe.
func TestWipePreserveTables(t *testing.T) {
	mustPreserve := []string{"collectives", "partners", "workspaces", "agents", "agent_acls", "integrations", "network_membership", "platform_model_admins"}
	for _, tbl := range mustPreserve {
		if !wipePreserveTables[tbl] {
			t.Errorf("expected %q to be preserved", tbl)
		}
	}

	mustWipe := []string{"projects", "review_threads", "consultancy_engagements", "tickets", "forums", "invitations"}
	for _, tbl := range mustWipe {
		if wipePreserveTables[tbl] {
			t.Errorf("expected %q NOT to be preserved (it's narrative content)", tbl)
		}
	}
}
