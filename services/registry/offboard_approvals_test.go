package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// approvalRows yields one fixed row per pending ID.
type approvalRows struct {
	pgx.Rows
	ids []string
	i   int
	err error
}

func (r *approvalRows) Next() bool { r.i++; return r.i <= len(r.ids) }
func (r *approvalRows) Err() error { return r.err }
func (r *approvalRows) Close()     {}
func (r *approvalRows) Scan(dest ...any) error {
	id := r.ids[r.i-1]
	for i, v := range []string{id, "outbox-" + id, "c1", "caller", "agent", "helper", "owner", "assistant"} {
		*(dest[i].(*string)) = v
	}
	*(dest[8].(*[]byte)) = []byte(`{"message":"hi"}`)
	return nil
}

type approvalTx struct {
	pgx.Tx
	rows      *approvalRows
	queryArgs []any
	events    [][]any
	execErr   error
}

func (t *approvalTx) Query(_ context.Context, _ string, args ...any) (pgx.Rows, error) {
	t.queryArgs = args
	return t.rows, nil
}

func (t *approvalTx) Exec(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	t.events = append(t.events, args)
	return pgconn.CommandTag{}, t.execErr
}

func TestStopWaitingApprovals(t *testing.T) {
	t.Run("one event per stopped approval, decided by the admin", func(t *testing.T) {
		tx := &approvalTx{rows: &approvalRows{ids: []string{"p1", "p2"}}}
		if err := stopWaitingApprovals(context.Background(), tx, "c1", "owner", "admin"); err != nil {
			t.Fatal(err)
		}
		if got := tx.queryArgs[2]; got != "admin" {
			t.Errorf("decided_by = %v, want the admin", got)
		}
		if len(tx.events) != 2 {
			t.Fatalf("events = %d, want 2", len(tx.events))
		}
		var ev map[string]any
		if err := json.Unmarshal(tx.events[0][2].([]byte), &ev); err != nil {
			t.Fatal(err)
		}
		// The keys the gateway's stop event carries.
		for _, k := range []string{"outbox_id", "collective_id", "caller_partner", "agent_id", "agent_name",
			"owner_partner", "engagement_level", "status", "request_payload", "response_payload", "occurred_at"} {
			if _, ok := ev[k]; !ok {
				t.Errorf("event lacks %q", k)
			}
		}
		if ev["status"] != "stopped" || ev["outbox_id"] != tx.events[0][0] {
			t.Errorf("status = %v, outbox_id = %v", ev["status"], ev["outbox_id"])
		}
		if resp, _ := ev["response_payload"].(map[string]any); resp["pending_id"] != "p1" {
			t.Errorf("pending_id = %v, want p1", resp["pending_id"])
		}
	})

	t.Run("nothing waiting writes nothing", func(t *testing.T) {
		tx := &approvalTx{rows: &approvalRows{}}
		if err := stopWaitingApprovals(context.Background(), tx, "c1", "owner", "admin"); err != nil {
			t.Fatal(err)
		}
		if len(tx.events) != 0 {
			t.Errorf("events = %d, want 0", len(tx.events))
		}
	})

	t.Run("a failed read or event write is returned", func(t *testing.T) {
		boom := errors.New("boom")
		for name, tx := range map[string]*approvalTx{
			"read":  {rows: &approvalRows{err: boom}},
			"write": {rows: &approvalRows{ids: []string{"p1"}}, execErr: boom},
		} {
			if err := stopWaitingApprovals(context.Background(), tx, "c1", "owner", "admin"); !errors.Is(err, boom) {
				t.Errorf("%s: err = %v, want boom", name, err)
			}
		}
	})
}
