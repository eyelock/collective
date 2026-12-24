package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// savepointTx stands in for the batch transaction and its savepoint. The
// embedded interface is nil, so any other call panics.
type savepointTx struct {
	pgx.Tx
	beginErr, rollbackErr error
	committed, rolledBack bool
}

func (s *savepointTx) Begin(context.Context) (pgx.Tx, error) { return s, s.beginErr }
func (s *savepointTx) Commit(context.Context) error          { s.committed = true; return nil }
func (s *savepointTx) Rollback(context.Context) error        { s.rolledBack = true; return s.rollbackErr }

func TestStoreRecord(t *testing.T) {
	dataErr := &pgconn.PgError{Code: "22P02"}
	integrityErr := &pgconn.PgError{Code: "23503"}
	otherPgErr := &pgconn.PgError{Code: "40001"}
	plainErr := errors.New("connection lost")
	beginErr := errors.New("begin failed")
	rollbackErr := errors.New("rollback failed")

	for _, tc := range []struct {
		name       string
		tx         savepointTx
		writeErr   error
		stored     bool
		wantErr    error
		skipped    int64
		committed  bool
		rolledBack bool
	}{
		{name: "stored", stored: true, committed: true},
		{name: "data error", writeErr: dataErr, skipped: 1, rolledBack: true},
		{name: "integrity error", writeErr: integrityErr, skipped: 1, rolledBack: true},
		{name: "other database error", writeErr: otherPgErr, wantErr: otherPgErr, rolledBack: true},
		{name: "other error", writeErr: plainErr, wantErr: plainErr, rolledBack: true},
		{name: "no savepoint", tx: savepointTx{beginErr: beginErr}, wantErr: beginErr},
		{name: "rollback fails", tx: savepointTx{rollbackErr: rollbackErr}, writeErr: dataErr, wantErr: rollbackErr, rolledBack: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := tc.tx
			before := skippedRecords.Load()
			stored, err := storeRecord(context.Background(), slog.New(slog.DiscardHandler), &tx, derivedNotification{},
				func(pgx.Tx) error { return tc.writeErr })
			if stored != tc.stored || !errors.Is(err, tc.wantErr) {
				t.Errorf("got (%v, %v), want (%v, %v)", stored, err, tc.stored, tc.wantErr)
			}
			if got := skippedRecords.Load() - before; got != tc.skipped {
				t.Errorf("skipped %d, want %d", got, tc.skipped)
			}
			if tx.committed != tc.committed || tx.rolledBack != tc.rolledBack {
				t.Errorf("committed %v, rolled back %v", tx.committed, tx.rolledBack)
			}
		})
	}
}

func TestDeriveNotifications_GroupsOnlyByUUID(t *testing.T) {
	const conv = "6f1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	for _, tc := range []struct{ name, conversationID, wantType, wantSubject string }{
		{"uuid", conv, "ask_conversation_answered", conv},
		{"other text", "conv-1", "ask_answered", "outbox-1"},
	} {
		req, _ := json.Marshal(map[string]any{"question": "q", "conversation_id": tc.conversationID})
		got := deriveNotifications("assistant", "ok", "caller", "owner", "outbox-1", "agent", req, nil, nil)
		if len(got) != 1 || got[0].Type != tc.wantType || got[0].SubjectID != tc.wantSubject {
			t.Errorf("%s: got %+v", tc.name, got)
		}
	}
}

func TestPreviewsKeepWholeCharacters(t *testing.T) {
	long := strings.Repeat("a", 199) + "é and more"
	req, _ := json.Marshal(map[string]any{"question": long, "text": long})
	rc := &reviewContext{threadID: "t", otherParty: "p"}
	for name, got := range map[string][]derivedNotification{
		"ask":    deriveNotifications("assistant", "ok", "caller", "owner", "o", "agent", req, nil, nil),
		"review": deriveNotifications("review", "turn", "caller", "owner", "o", "agent", req, nil, rc),
		"consultancy": deriveNotifications("consultancy", "turn", "caller", "owner", "o", "agent", req,
			json.RawMessage(`{"engagement_id":"e","other_party":"p"}`), nil),
	} {
		if len(got) != 1 || !utf8.ValidString(got[0].Preview) || len(got[0].Preview) > previewLimit {
			t.Errorf("%s: got %+v", name, got)
		}
	}
}
