package main

import (
	"context"
	"errors"
	"testing"
)

// countingSkillStore counts EnabledSkillsForAgent round-trips.
type countingSkillStore struct {
	fakeSkillStore
	calls map[string]int
	fail  bool
}

func (c *countingSkillStore) EnabledSkillsForAgent(_ context.Context, agentID string) ([]skillRuntimeRow, error) {
	c.calls[agentID]++
	if c.fail {
		return nil, errors.New("db down")
	}
	return []skillRuntimeRow{{ID: "skill-" + agentID}}, nil
}

func TestEnabledSkills_OneFetchPerAgentPerRequest(t *testing.T) {
	store := &countingSkillStore{calls: map[string]int{}}
	s := &server{skillRuntime: store}
	ctx := withEnabledSkillsMemo(context.Background())

	// The three routed-interact consumers (#529): injection, hint check, routing tier.
	for i := 0; i < 3; i++ {
		rows, err := s.enabledSkills(ctx, "agent-a")
		if err != nil || len(rows) != 1 || rows[0].ID != "skill-agent-a" {
			t.Fatalf("call %d: rows=%v err=%v", i, rows, err)
		}
	}
	if store.calls["agent-a"] != 1 {
		t.Fatalf("agent-a fetched %d times within one request, want 1", store.calls["agent-a"])
	}
	if _, err := s.enabledSkills(ctx, "agent-b"); err != nil || store.calls["agent-b"] != 1 {
		t.Fatalf("a different agent must get its own fetch: calls=%v err=%v", store.calls, err)
	}
}

func TestEnabledSkills_NoMemoFetchesEveryTime(t *testing.T) {
	store := &countingSkillStore{calls: map[string]int{}}
	s := &server{skillRuntime: store}
	for i := 0; i < 2; i++ {
		_, _ = s.enabledSkills(context.Background(), "agent-a")
	}
	if store.calls["agent-a"] != 2 {
		t.Fatalf("without a memo every caller fetches: got %d, want 2", store.calls["agent-a"])
	}
}

func TestEnabledSkills_ErrorsAreNotCached(t *testing.T) {
	store := &countingSkillStore{calls: map[string]int{}, fail: true}
	s := &server{skillRuntime: store}
	ctx := withEnabledSkillsMemo(context.Background())
	if _, err := s.enabledSkills(ctx, "agent-a"); err == nil {
		t.Fatal("expected the store error")
	}
	store.fail = false
	if rows, err := s.enabledSkills(ctx, "agent-a"); err != nil || len(rows) != 1 {
		t.Fatalf("a retry after an error must refetch: rows=%v err=%v", rows, err)
	}
	if store.calls["agent-a"] != 2 {
		t.Fatalf("calls = %d, want 2 (error not cached)", store.calls["agent-a"])
	}
}
