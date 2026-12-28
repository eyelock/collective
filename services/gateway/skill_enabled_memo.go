package main

import (
	"context"
	"sync"
)

// enabledSkillsMemo caches EnabledSkillsForAgent for the life of one request
// (#529). A routed interact needs the agent's enabled skills three times:
// skill injection (composeSkillsContext), primary-skill hint verification and
// the skill-routing tier. Without the memo each is its own DB round-trip.
type enabledSkillsMemo struct {
	mu   sync.Mutex
	rows map[string][]skillRuntimeRow
}

type enabledSkillsMemoKey struct{}

// withEnabledSkillsMemo returns ctx carrying a per-request memo. A memo already
// there is kept: an agent-eval run loads its skills once for all of its cases.
func withEnabledSkillsMemo(ctx context.Context) context.Context {
	if _, ok := ctx.Value(enabledSkillsMemoKey{}).(*enabledSkillsMemo); ok {
		return ctx
	}
	return context.WithValue(ctx, enabledSkillsMemoKey{}, &enabledSkillsMemo{rows: map[string][]skillRuntimeRow{}})
}

// enabledSkills returns the agent's enabled skills, from the request's memo
// when ctx carries one. Errors are not cached, so a later caller retries.
// Callers must treat the returned slice as read-only: it is shared.
func (s *server) enabledSkills(ctx context.Context, agentID string) ([]skillRuntimeRow, error) {
	memo, _ := ctx.Value(enabledSkillsMemoKey{}).(*enabledSkillsMemo)
	if memo != nil {
		memo.mu.Lock()
		rows, ok := memo.rows[agentID]
		memo.mu.Unlock()
		if ok {
			return rows, nil
		}
	}
	rows, err := s.skillRuntime.EnabledSkillsForAgent(ctx, agentID)
	if err == nil && memo != nil {
		memo.mu.Lock()
		memo.rows[agentID] = rows
		memo.mu.Unlock()
	}
	return rows, err
}
