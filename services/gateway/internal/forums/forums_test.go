package forums

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// TestExtractResponseText_AdditionalBranches covers the branches not reached
// by TestExtractResponseText in store_test.go:
//   - empty named field (k == "" guard)
//   - fallback to "text" and "message"
//   - non-string value (skipped)
//   - empty-string value (skipped)
func TestExtractResponseText_AdditionalBranches(t *testing.T) {
	// Empty field name → the k=="" guard skips it and falls through to "answer" etc.
	if got := extractResponseText(json.RawMessage(`{"text":"via-text"}`), ""); got != "via-text" {
		t.Errorf("empty field, text fallback: got %q, want via-text", got)
	}

	// Fallback to "message" when no other key matches.
	if got := extractResponseText(json.RawMessage(`{"message":"news"}`), ""); got != "news" {
		t.Errorf("message fallback: got %q, want news", got)
	}

	// Value is not a string → skipped, returns "".
	if got := extractResponseText(json.RawMessage(`{"text":42}`), ""); got != "" {
		t.Errorf("non-string value: got %q, want empty", got)
	}

	// Empty string value → skipped (must be non-empty).
	if got := extractResponseText(json.RawMessage(`{"text":""}`), ""); got != "" {
		t.Errorf("empty-string value: got %q, want empty", got)
	}

	// No matching field at all.
	if got := extractResponseText(json.RawMessage(`{"other":"nope"}`), ""); got != "" {
		t.Errorf("no match: got %q, want empty", got)
	}
}

// TestPreview_Truncation pins the 200-char boundary in preview().
func TestPreview_Truncation(t *testing.T) {
	if got := preview("hi"); got != "hi" {
		t.Errorf("preview(short) = %q", got)
	}
	s201 := string(make([]byte, 201))
	if got := preview(s201); len(got) != 200 {
		t.Errorf("preview(201) length = %d, want 200", len(got))
	}
}

// A member with no integration to post to, or whose proof cannot be read, has
// no handle to be posted as.
func TestMemberSlackHandle_NoneWhenItCannotBeRead(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://nobody@127.0.0.1:1/none?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	d := &Deps{DB: pool}

	for _, integrationID := range []string{"", "i1"} {
		if got := d.MemberSlackHandle(context.Background(), "c0", "p1", integrationID); got != "" {
			t.Errorf("MemberSlackHandle(integration %q) = %q, want none", integrationID, got)
		}
	}
}
