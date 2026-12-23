package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/libs/skills"
)

// ivLen is the AES-GCM nonce length the workspace_keys storage format uses:
// each key_ciphertext column is iv (12 bytes) || ciphertext. This mirrors
// services/registry/workspace_key_store.go exactly — same wire format, so a
// re-wrapped value is byte-compatible with what the services read.
const ivLen = 12

// Report summarises a rotation run.
type Report struct {
	Total     int  // rows found in workspace_keys
	Rewrapped int  // rows successfully re-wrapped (+verified)
	DryRun    bool // true => nothing was committed
}

// rewrapCiphertext re-wraps one stored `iv||ciphertext` workspace-key value from
// oldRoot to newRoot, and verifies the result decrypts back to the SAME workspace
// key under newRoot before returning it. It reuses libs/skills.WrapKey/UnwrapKey —
// the exact primitives the services use — so there is no chance of format drift.
//
// It is pure (no DB, no globals): the whole correctness story is unit-testable on
// fixture rows without a database.
func rewrapCiphertext(stored, oldRoot, newRoot []byte) ([]byte, error) {
	if len(stored) < ivLen+1 {
		return nil, fmt.Errorf("stored value too short (%d bytes; need iv[%d]+ciphertext)", len(stored), ivLen)
	}
	iv := stored[:ivLen]
	ct := stored[ivLen:]

	// Unwrap with the OLD root. Failure here means this row was not wrapped by the
	// key we were told is current — abort rather than guess (guards a wrong old key
	// or a double application).
	raw, err := skills.UnwrapKey(ct, iv, oldRoot)
	if err != nil {
		return nil, fmt.Errorf("unwrap with old root: %w", err)
	}

	// Re-wrap with the NEW root.
	newCt, newIV, err := skills.WrapKey(raw, newRoot)
	if err != nil {
		return nil, fmt.Errorf("wrap with new root: %w", err)
	}

	// Verify the round-trip under the new root BEFORE we ever persist it.
	check, err := skills.UnwrapKey(newCt, newIV, newRoot)
	if err != nil {
		return nil, fmt.Errorf("verify unwrap with new root: %w", err)
	}
	if !bytes.Equal(check, raw) {
		return nil, errors.New("verify mismatch: re-wrapped key does not round-trip to the original")
	}

	// Re-encode as iv || ciphertext, matching the storage format.
	out := make([]byte, len(newIV)+len(newCt))
	copy(out, newIV)
	copy(out[len(newIV):], newCt)
	return out, nil
}

// txConn is the slice of pgx.Conn that Rewrap needs — just enough to begin a
// transaction. Lets a test substitute a fake without a live database.
type txConn interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Rewrap re-wraps EVERY workspace_keys row from oldRoot to newRoot inside a single
// transaction. It is fail-loud-never-partial: any error returns with the
// transaction rolled back, so the table is left exactly as it was. When dryRun is
// true every row is re-wrapped and verified but the transaction is always rolled
// back, proving the rotation will succeed without changing anything.
func Rewrap(ctx context.Context, conn txConn, oldRoot, newRoot []byte, dryRun bool) (Report, error) {
	rep := Report{DryRun: dryRun}

	tx, err := conn.Begin(ctx)
	if err != nil {
		return rep, fmt.Errorf("begin: %w", err)
	}
	// Rollback is a no-op after a successful Commit; on every error path it is what
	// guarantees the table is untouched.
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock the existing rows for the duration so a concurrent writer can't mutate a
	// key mid-rotation. (New rows created during the window are an operational
	// concern — quiesce the writers; see the package doc / runbook.) We read every
	// row into memory first: workspace_keys is small (one per workspace) and pgx
	// requires the rows cursor be drained before issuing updates on the same conn.
	rows, err := tx.Query(ctx, `SELECT workspace_id, key_ciphertext FROM workspace_keys FOR UPDATE`)
	if err != nil {
		return rep, fmt.Errorf("select workspace_keys: %w", err)
	}
	type keyRow struct {
		id     uuid.UUID
		stored []byte
	}
	var all []keyRow
	for rows.Next() {
		var r keyRow
		if err := rows.Scan(&r.id, &r.stored); err != nil {
			rows.Close()
			return rep, fmt.Errorf("scan workspace_keys: %w", err)
		}
		all = append(all, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return rep, fmt.Errorf("iterate workspace_keys: %w", err)
	}
	rep.Total = len(all)

	for _, r := range all {
		newStored, err := rewrapCiphertext(r.stored, oldRoot, newRoot)
		if err != nil {
			return rep, fmt.Errorf("workspace key %s: %w (nothing committed)", r.id, err)
		}
		if !dryRun {
			if _, err := tx.Exec(ctx,
				`UPDATE workspace_keys SET key_ciphertext = $2, rotated_at = now() WHERE workspace_id = $1`,
				r.id, newStored,
			); err != nil {
				return rep, fmt.Errorf("workspace key %s: update: %w (rolled back)", r.id, err)
			}
		}
		rep.Rewrapped++
	}

	if dryRun {
		// Deliberately do not commit — the deferred Rollback discards everything.
		return rep, nil
	}
	if err := tx.Commit(ctx); err != nil {
		return rep, fmt.Errorf("commit: %w", err)
	}
	return rep, nil
}
