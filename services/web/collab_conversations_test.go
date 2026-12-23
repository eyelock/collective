package main

import (
	"strings"
	"testing"
)

// ADR-0078 — the read-side grouping lens. askCollabs collapses the turns sharing
// one conversation_id into a single stream row and leaves unstamped asks as
// one-per-row. These are pure (nil resolver — the rows carry usernames).

func mkAsk(id, conv, q, status, occurred, asker, owner string) map[string]any {
	return map[string]any{
		"id":              id,
		"conversation_id": conv,
		"question":        q,
		"answer":          "an answer",
		"status":          status,
		"occurred_at":     occurred,
		"asker_username":  asker,
		"asker_partner":   "p-" + asker,
		"owner_username":  owner,
		"owner_partner":   "p-" + owner,
		"agent_name":      "tell-me-a-joke",
	}
}

func TestAskCollabs_groupsAConversationIntoOneRow(t *testing.T) {
	// Gateway order is newest-first: turn 3, 2, 1 of one conversation.
	rows := []map[string]any{
		mkAsk("o3", "conv-1", "And generics?", "ok", "2026-06-05T12:02:00Z", "sam", "kai"),
		mkAsk("o2", "conv-1", "What about Go?", "ok", "2026-06-05T12:01:00Z", "sam", "kai"),
		mkAsk("o1", "conv-1", "Tell me a joke", "ok", "2026-06-05T12:00:00Z", "sam", "kai"),
	}
	out := askCollabs(rows, "p-sam", nil)

	if len(out) != 1 {
		t.Fatalf("want 1 grouped row, got %d", len(out))
	}
	c := out[0]
	if c.Title != "Tell me a joke" {
		t.Errorf("title should be the FIRST turn's question, got %q", c.Title)
	}
	if c.Summary != "3 turns" {
		t.Errorf("summary should be the turn count, got %q", c.Summary)
	}
	if c.Updated != "2026-06-05T12:02:00Z" {
		t.Errorf("updated should be the LATEST turn's activity, got %q", c.Updated)
	}
	if c.Href != "/collab/conversation/conv-1" {
		t.Errorf("href should point at the stitched conversation page, got %q", c.Href)
	}
	if c.ID != "conv:conv-1" {
		t.Errorf("id should be conv-prefixed, got %q", c.ID)
	}
	// No UUID leaks into the user-facing title.
	if c.Title == "conv-1" {
		t.Error("conversation id must never be the title")
	}
}

func TestAskCollabs_ungroupedAsksStayOnePerRow(t *testing.T) {
	rows := []map[string]any{
		mkAsk("o1", "", "Lone ask one", "ok", "2026-06-05T12:00:00Z", "sam", "kai"),
		mkAsk("o2", "", "Lone ask two", "ok", "2026-06-05T12:01:00Z", "sam", "kai"),
	}
	out := askCollabs(rows, "p-sam", nil)
	if len(out) != 2 {
		t.Fatalf("unstamped asks must not group: want 2, got %d", len(out))
	}
	for _, c := range out {
		if !strings.HasPrefix(c.Href, "/collab/ask/") || !strings.HasPrefix(c.ID, "ask:") {
			t.Errorf("ungrouped ask should keep the ask href/id, got id=%q href=%q", c.ID, c.Href)
		}
	}
}

func TestAskCollabs_mixedGroupedAndUngrouped(t *testing.T) {
	rows := []map[string]any{
		mkAsk("o3", "conv-1", "Grouped B", "ok", "2026-06-05T12:03:00Z", "sam", "kai"),
		mkAsk("o2", "", "Lone", "ok", "2026-06-05T12:02:00Z", "sam", "kai"),
		mkAsk("o1", "conv-1", "Grouped A", "ok", "2026-06-05T12:01:00Z", "sam", "kai"),
	}
	out := askCollabs(rows, "p-sam", nil)
	// One conv row + one lone ask = 2 rows.
	if len(out) != 2 {
		t.Fatalf("want 2 rows (1 conversation + 1 lone ask), got %d", len(out))
	}
	var conv, lone int
	for _, c := range out {
		switch c.ID {
		case "conv:conv-1":
			conv++
			if c.Summary != "2 turns" {
				t.Errorf("conversation should count 2 turns, got %q", c.Summary)
			}
		case "ask:o2":
			lone++
		}
	}
	if conv != 1 || lone != 1 {
		t.Errorf("expected exactly one conv row and one lone ask, got conv=%d lone=%d", conv, lone)
	}
}
