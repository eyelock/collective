package main

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// --- fake pgx.Rows ---

type fakeRows struct {
	ids     []uuid.UUID
	stored  [][]byte
	pos     int
	scanErr error
	iterErr error
}

func (r *fakeRows) Next() bool {
	if r.pos < len(r.ids) {
		r.pos++
		return true
	}
	return false
}
func (r *fakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	*dest[0].(*uuid.UUID) = r.ids[r.pos-1]
	*dest[1].(*[]byte) = r.stored[r.pos-1]
	return nil
}
func (r *fakeRows) Close()                                       {}
func (r *fakeRows) Err() error                                   { return r.iterErr }
func (r *fakeRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *fakeRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *fakeRows) Values() ([]any, error)                       { return nil, nil }
func (r *fakeRows) RawValues() [][]byte                          { return nil }
func (r *fakeRows) Conn() *pgx.Conn                              { return nil }
func (r *fakeRows) TypeMap() *pgtype.Map                         { return nil }

// --- fake pgx.Tx ---

type fakeTx struct {
	rows      pgx.Rows
	queryErr  error
	execErr   error
	commitErr error
}

func (m *fakeTx) Begin(ctx context.Context) (pgx.Tx, error) { return nil, nil }
func (m *fakeTx) Commit(ctx context.Context) error          { return m.commitErr }
func (m *fakeTx) Rollback(ctx context.Context) error        { return nil }
func (m *fakeTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if m.queryErr != nil {
		return nil, m.queryErr
	}
	return m.rows, nil
}
func (m *fakeTx) Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, m.execErr
}
func (m *fakeTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row { return nil }
func (m *fakeTx) CopyFrom(ctx context.Context, tableName pgx.Identifier, columnNames []string, rowSrc pgx.CopyFromSource) (int64, error) {
	return 0, nil
}
func (m *fakeTx) SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults { return nil }
func (m *fakeTx) LargeObjects() pgx.LargeObjects                               { return pgx.LargeObjects{} }
func (m *fakeTx) Prepare(ctx context.Context, name, sql string) (*pgconn.StatementDescription, error) {
	return nil, nil
}
func (m *fakeTx) Conn() *pgx.Conn { return nil }

// --- fake txConn ---

type fakeConn struct {
	tx  pgx.Tx
	err error
}

func (c *fakeConn) Begin(ctx context.Context) (pgx.Tx, error) {
	return c.tx, c.err
}

// makeFixtureRows builds N workspace-key rows wrapped under root,
// matching the workspace_keys storage format: iv || ciphertext.
func makeFixtureRows(t *testing.T, n int, root []byte) ([]uuid.UUID, [][]byte) {
	t.Helper()
	ids := make([]uuid.UUID, n)
	stored := make([][]byte, n)
	for i := range ids {
		ids[i] = uuid.New()
		stored[i] = makeStored(t, mustRand(t, 32), root)
	}
	return ids, stored
}

// --- Rewrap tests (mock-DB, no live Postgres required) ---

// TestRewrapBeginFails: conn.Begin error propagates.
func TestRewrapBeginFails(t *testing.T) {
	conn := &fakeConn{err: errors.New("connect failed")}
	_, err := Rewrap(context.Background(), conn, mustRand(t, 32), mustRand(t, 32), false)
	if err == nil {
		t.Fatal("expected error from Begin, got nil")
	}
}

// TestRewrapQueryFails: tx.Query error propagates.
func TestRewrapQueryFails(t *testing.T) {
	tx := &fakeTx{queryErr: errors.New("query failed")}
	conn := &fakeConn{tx: tx}
	_, err := Rewrap(context.Background(), conn, mustRand(t, 32), mustRand(t, 32), false)
	if err == nil {
		t.Fatal("expected error from Query, got nil")
	}
}

// TestRewrapScanFails: rows.Scan error on the first row propagates.
func TestRewrapScanFails(t *testing.T) {
	oldRoot := mustRand(t, 32)
	ids, stored := makeFixtureRows(t, 1, oldRoot)
	rows := &fakeRows{ids: ids, stored: stored, scanErr: errors.New("scan failed")}
	conn := &fakeConn{tx: &fakeTx{rows: rows}}
	_, err := Rewrap(context.Background(), conn, oldRoot, mustRand(t, 32), false)
	if err == nil {
		t.Fatal("expected error from Scan, got nil")
	}
}

// TestRewrapRowsErrFails: rows.Err after iteration propagates.
func TestRewrapRowsErrFails(t *testing.T) {
	rows := &fakeRows{iterErr: errors.New("rows error")}
	conn := &fakeConn{tx: &fakeTx{rows: rows}}
	_, err := Rewrap(context.Background(), conn, mustRand(t, 32), mustRand(t, 32), false)
	if err == nil {
		t.Fatal("expected error from Rows.Err, got nil")
	}
}

// TestRewrapDryRunEmpty: empty table + dryRun=true → zero totals, no commit.
func TestRewrapDryRunEmpty(t *testing.T) {
	conn := &fakeConn{tx: &fakeTx{rows: &fakeRows{}}}
	rep, err := Rewrap(context.Background(), conn, mustRand(t, 32), mustRand(t, 32), true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rep.Total != 0 || rep.Rewrapped != 0 || !rep.DryRun {
		t.Fatalf("unexpected report: %+v", rep)
	}
}

// TestRewrapDryRunWithRows: dry-run verifies all rows without committing.
func TestRewrapDryRunWithRows(t *testing.T) {
	oldRoot := mustRand(t, 32)
	newRoot := mustRand(t, 32)
	const n = 3
	ids, stored := makeFixtureRows(t, n, oldRoot)
	rows := &fakeRows{ids: ids, stored: stored}
	conn := &fakeConn{tx: &fakeTx{rows: rows}}
	rep, err := Rewrap(context.Background(), conn, oldRoot, newRoot, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rep.Total != n || rep.Rewrapped != n || !rep.DryRun {
		t.Fatalf("unexpected report: %+v", rep)
	}
}

// TestRewrapSuccess: normal run wraps all rows and commits.
func TestRewrapSuccess(t *testing.T) {
	oldRoot := mustRand(t, 32)
	newRoot := mustRand(t, 32)
	const n = 2
	ids, stored := makeFixtureRows(t, n, oldRoot)
	rows := &fakeRows{ids: ids, stored: stored}
	conn := &fakeConn{tx: &fakeTx{rows: rows}}
	rep, err := Rewrap(context.Background(), conn, oldRoot, newRoot, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rep.Total != n || rep.Rewrapped != n || rep.DryRun {
		t.Fatalf("unexpected report: %+v", rep)
	}
}

// TestRewrapExecFails: tx.Exec failure during update propagates.
func TestRewrapExecFails(t *testing.T) {
	oldRoot := mustRand(t, 32)
	ids, stored := makeFixtureRows(t, 1, oldRoot)
	rows := &fakeRows{ids: ids, stored: stored}
	tx := &fakeTx{rows: rows, execErr: errors.New("exec failed")}
	conn := &fakeConn{tx: tx}
	_, err := Rewrap(context.Background(), conn, oldRoot, mustRand(t, 32), false)
	if err == nil {
		t.Fatal("expected error from Exec, got nil")
	}
}

// TestRewrapCommitFails: tx.Commit failure propagates.
func TestRewrapCommitFails(t *testing.T) {
	tx := &fakeTx{rows: &fakeRows{}, commitErr: errors.New("commit failed")}
	conn := &fakeConn{tx: tx}
	_, err := Rewrap(context.Background(), conn, mustRand(t, 32), mustRand(t, 32), false)
	if err == nil {
		t.Fatal("expected error from Commit, got nil")
	}
}

// TestRewrapCiphertextWrapError: rewrapCiphertext propagates a WrapKey failure
// (non-AES-key-length newRoot hits the error path at the wrap step).
func TestRewrapCiphertextWrapError(t *testing.T) {
	oldRoot := mustRand(t, 32)
	badNewRoot := mustRand(t, 7) // not a valid AES key length (must be 16/24/32)
	stored := makeStored(t, mustRand(t, 32), oldRoot)
	_, err := rewrapCiphertext(stored, oldRoot, badNewRoot)
	if err == nil {
		t.Fatal("expected error for invalid new-root key length, got nil")
	}
}
