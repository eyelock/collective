package forums

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

type recordingTx struct {
	statements []string
	failAt     int // 1-based; 0 never fails
}

var errExec = errors.New("exec failed")

func (r *recordingTx) Exec(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	r.statements = append(r.statements, strings.Join(strings.Fields(sql), " "))
	if len(r.statements) == r.failAt {
		return pgconn.CommandTag{}, errExec
	}
	return pgconn.CommandTag{}, nil
}

// A message's posted_at is taken from the clock while the transaction holds its
// discussion's row, so it follows commit order.
func TestAppendMessage_LocksDiscussionThenStampsTheMessage(t *testing.T) {
	tx := &recordingTx{}
	m := MessageInsert{DiscussionID: "d", AuthorPartner: "p", AttributesJSON: []byte(`{}`)}
	if err := appendMessage(context.Background(), tx, m, []byte(`{}`)); err != nil {
		t.Fatalf("append: %v", err)
	}
	want := []string{"UPDATE discussions", "INSERT INTO discussion_messages", "INSERT INTO outbox_events"}
	if len(tx.statements) != len(want) {
		t.Fatalf("statements = %q; want %d", tx.statements, len(want))
	}
	for i, prefix := range want {
		if !strings.HasPrefix(tx.statements[i], prefix) {
			t.Errorf("statement %d = %q; want %s", i+1, tx.statements[i], prefix)
		}
	}
	if insert := tx.statements[1]; !strings.Contains(insert, "posted_at)") || !strings.Contains(insert, "clock_timestamp()") {
		t.Errorf("message insert = %q; want posted_at set to clock_timestamp()", insert)
	}
}

func TestAppendMessage_StopsAtTheFirstFailure(t *testing.T) {
	for failAt := 1; failAt <= 3; failAt++ {
		tx := &recordingTx{failAt: failAt}
		err := appendMessage(context.Background(), tx, MessageInsert{AuthorAgent: "a"}, nil)
		if !errors.Is(err, errExec) || len(tx.statements) != failAt {
			t.Errorf("failing statement %d: err = %v after %d statements", failAt, err, len(tx.statements))
		}
	}
}
