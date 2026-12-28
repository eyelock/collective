// Package onboarding implements Wave 3 C8 — guided onboarding (extracted
// ADR-0176 Tier 1).
//
// The onboarding-guide agent is a real Collective agent seeded in c0. When
// it's invoked, the gateway computes the caller's progress_level from
// existing tables (no new schema) and either:
//   - returns a canned step-aware response (no LLM key, or fallback path)
//   - augments the LLM system prompt with the progress hint (LLM path)
//
// Progress levels:
//
//	0 = no workspace owned
//	1 = workspace exists, no agent
//	2 = agent exists, none published
//	3 = at least one publish — fully onboarded
package onboarding

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Progress computes the caller's onboarding progress level. Returns 0 on any
// DB error — fail-soft so a transient error still gives the Partner a useful
// (initial-step) response.
func Progress(ctx context.Context, db *pgxpool.Pool, collectiveID, partnerID string) int {
	var hasWorkspace, hasAgent, hasPublish bool
	err := db.QueryRow(ctx, `
		SELECT
		  EXISTS(SELECT 1 FROM workspaces      WHERE collective_id = $1 AND slug = (SELECT username FROM partners WHERE id = $2)),
		  EXISTS(SELECT 1 FROM agents          WHERE collective_id = $1 AND owner_partner = $2),
		  EXISTS(SELECT 1 FROM agent_publications WHERE collective_id = $1 AND owner_partner = $2)
	`, collectiveID, partnerID).Scan(&hasWorkspace, &hasAgent, &hasPublish)
	if err != nil {
		return 0
	}
	switch {
	case hasPublish:
		return 3
	case hasAgent:
		return 2
	case hasWorkspace:
		return 1
	default:
		return 0
	}
}

// InvokeCanned returns a step-aware response for the onboarding-guide agent.
// Called when no LLM key is configured, or as a fallback when an LLM call
// fails.
func InvokeCanned(level int, field string) (json.RawMessage, string) {
	if field == "" {
		field = "guidance"
	}
	var msg string
	switch level {
	case 0:
		msg = "Welcome! You don't have a workspace yet. On first sign-in the web creates one for you — sign in at http://localhost:7500. If you're already signed in, refresh; your workspace then appears under your own name in the sidebar. Ping me again once you can see it."
	case 1:
		msg = "Workspace ✓. Next: create your first agent. The wizard is the easiest path — in the sidebar, Agents → + New agent. Power users can run: `collective workspace agent create -name my-first-agent -prompt 'what it does'`. Come back when you've got one."
	case 2:
		msg = "Agent ✓. Next: publish it so other members can find it. Publishing is the one command-line step: `collective publish <agent_id>`. After that you'll be done with onboarding — and other members can find your agent in the marketplace. Almost there."
	case 3:
		msg = "Fully onboarded — workspace, agent, publish, all in place. Nice work. Anything else you need, ask me — but you've outgrown me. Try the channel adapters (`collective channels add -type ...`), the review engagement level, or browse other Partners' agents via `collective marketplace`."
	default:
		msg = "I don't know what stage you're at, but try `collective workspace agent list` to see what's around."
	}
	body, _ := json.Marshal(map[string]any{
		field:            msg,
		"progress_level": level,
	})
	return body, "ok"
}

// ProgressHint is for the LLM path — appended to the agent's system prompt so
// the LLM has the context it needs without a system prompt rewrite.
func ProgressHint(level int) string {
	return fmt.Sprintf("\n\nContext: the Partner asking this has progress_level=%d (0=no workspace, 1=workspace, 2=agent, 3=fully published). Tailor your single next-step suggestion to this level.", level)
}
