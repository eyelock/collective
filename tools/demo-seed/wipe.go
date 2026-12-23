// wipe.go — clears a collective's demo-seed NARRATIVE content before a fresh
// run, so "reseed" means wipe-and-recreate rather than idempotent upsert.
//
// Explicitly NOT touched (per the c0-reseed design discussion):
//   - the collective row itself, and everything that establishes the base
//     personas' identity/scaffolding (partners, workspaces, agents, agent_acls,
//     roles/role_assignments/role_permissions/permissions) — those are baked
//     into migrations (00001_baseline.sql, 20260605180435_seed_prd_cast.sql),
//     not created by demo-seed, and are left exactly as they are;
//   - `network_membership` (the introducer↔associate edge, ADR-0077) — minted
//     Associate PARTNER ROWS are demo-seed's own content but, once minted,
//     their identity lives in the preserved `partners` table just like a base
//     persona's. The edge is only ever created inside the invitation-accept
//     transaction alongside a brand-new `partners` INSERT (invitations_store.go)
//     — there is no endpoint to attach an edge to an already-existing partner.
//     Wiping this table left every minted Associate's identity intact but its
//     relationship gone, and demo-seed's mintAssociate idempotency check (which
//     only verifies identity via /v1/members/names, ADR-0099 §3's "lapse
//     freezes, it does not erase") can't tell the difference — it silently
//     skipped re-minting, leaving every Associate reading as a bare Partner
//     after a wipe. Fixing that properly needs a new registry endpoint (attach
//     an edge to an existing partner) — out of scope here; preserving the
//     table is the correct scope for what a reseed's wipe should mean, same
//     rationale as preserving `integrations`: a relationship, once real,
//     shouldn't be silently unwindable by a content refresh;
//   - the unified `integrations` table (ADR-0086) in any owner_scope — real
//     external-system connections are painful to reconfigure, so a reseed
//     must never touch them;
//   - platform-wide tables that happen to carry a nullable collective_id
//     (roles' system rows) or none at all (llm_models, llm_price_book,
//     platform_model_admins (which names its account's collective and is
//     preserved by name below), webhook_deliveries — the last is a global replay-
//     protection dedup log, not collective-scoped, and must never be wiped by
//     a single collective's reseed).
//
// Everything else with a NOT NULL collective_id column is demo-seed's own
// narrative content (projects, reviews, consultancies, tickets, forums,
// bookings, invitations, messages, nominations, drafts, notifications, usage,
// interactions, …) and gets deleted for this collective_id before the runner
// repopulates it.
//
// Deletion order isn't hand-maintained: FKs are NOT ON DELETE CASCADE here by
// design (00001_baseline.sql), so instead of transcribing a ~70-table
// dependency graph by hand (fragile against schema drift), wipeCollective
// discovers every scoped table at runtime, then iterates attempt/retry passes
// — a table that still has dependents fails with an FK-violation and is
// retried after its dependents clear. The whole thing runs in one transaction:
// if it can't converge, nothing commits.
package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// wipePreserveTables are never touched by wipeCollective, regardless of
// whether they carry a collective_id column.
var wipePreserveTables = map[string]bool{
	"collectives":        true,
	"partners":           true,
	"workspaces":         true,
	"agents":             true,
	"agent_acls":         true,
	"roles":              true,
	"role_assignments":   true,
	"role_permissions":   true,
	"permissions":        true,
	"integrations":       true,
	"network_membership": true,
	// A platform-wide role (ADR-0150), not collective content: its
	// collective_id says which account holds it.
	"platform_model_admins": true,
}

// wipeCollective deletes every row scoped to collectiveID from every
// collective_id-bearing table except wipePreserveTables, in one transaction.
// Table order is discovered and retried until it converges (see file header);
// on non-convergence the transaction is rolled back and no partial wipe lands.
func wipeCollective(ctx context.Context, dsn, collectiveID string) error {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer conn.Close(ctx)

	tables, err := scopedTables(ctx, conn)
	if err != nil {
		return fmt.Errorf("discover collective-scoped tables: %w", err)
	}

	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() // no-op after a successful Commit

	remaining := tables
	var lastErrs map[string]error
	for len(remaining) > 0 {
		next := make([]string, 0, len(remaining))
		errs := make(map[string]error, len(remaining))
		cleared := 0
		for _, t := range remaining {
			// A SAVEPOINT per attempt: Postgres poisons the WHOLE transaction
			// on any error, including an FK violation we deliberately catch
			// to retry — without rolling back to a savepoint, the next DELETE
			// (even on an unrelated table) fails with the generic "current
			// transaction is aborted" (25P02), not isFKViolation's 23503, so
			// it was misreported under the wrong table's name and the retry
			// loop could never actually converge past the first violation.
			if _, err := tx.Exec(ctx, "SAVEPOINT wipe_attempt"); err != nil {
				return fmt.Errorf("savepoint before delete from %s: %w", t, err)
			}
			if _, err := tx.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE collective_id = $1`, t), collectiveID); err != nil {
				if !isFKViolation(err) {
					return fmt.Errorf("delete from %s: %w", t, err)
				}
				if _, rbErr := tx.Exec(ctx, "ROLLBACK TO SAVEPOINT wipe_attempt"); rbErr != nil {
					return fmt.Errorf("rollback to savepoint after FK violation on %s: %w", t, rbErr)
				}
				errs[t] = err
				next = append(next, t)
				continue
			}
			if _, err := tx.Exec(ctx, "RELEASE SAVEPOINT wipe_attempt"); err != nil {
				return fmt.Errorf("release savepoint after delete from %s: %w", t, err)
			}
			cleared++
		}
		if cleared == 0 {
			lastErrs = errs
			break
		}
		remaining = next
		lastErrs = nil
	}
	if len(remaining) > 0 {
		return fmt.Errorf("wipe did not converge — %d table(s) still blocked by FK: %v", len(remaining), lastErrs)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	fmt.Printf("   ✓ wiped %d table(s) for collective %s\n", len(tables), collectiveID)
	return nil
}

func isFKViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503" // foreign_key_violation
}

// scopedTables returns every base table in the public schema with a NOT NULL
// collective_id column, excluding wipePreserveTables.
func scopedTables(ctx context.Context, conn *pgx.Conn) ([]string, error) {
	rows, err := conn.Query(ctx, `
		SELECT c.table_name
		FROM information_schema.columns c
		JOIN information_schema.tables t
		  ON t.table_schema = c.table_schema AND t.table_name = c.table_name AND t.table_type = 'BASE TABLE'
		WHERE c.table_schema = 'public'
		  AND c.column_name = 'collective_id'
		  AND c.is_nullable = 'NO'
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if !wipePreserveTables[name] {
			out = append(out, name)
		}
	}
	return out, rows.Err()
}
