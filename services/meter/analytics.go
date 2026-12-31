// Per-agent interaction analytics — Phase 3 #5 (FR73).
//
//	GET /v1/analytics/agents[?since=YYYY-MM-DD][&to=YYYY-MM-DD]
//	  → one row per agent the caller may see (visibility.go): total volume, status breakdown, engagement
//	    breakdown, and an escalation rate (review+consultancy / total).
//
// Reads the usage_aggregates projection, which now carries engagement_level
// (ADR-0040) — no new write path. Latency percentiles and per-agent "common
// topics" are deliberately out of scope here: the former needs a duration_ms
// write-path through gateway→logger→interactions, the latter needs probe-
// candidate instrumentation. Both are deferred to their own slices (ADR-0040).
package main

import (
	"strings"
)

// agentAnalytics is one agent's rolled-up interaction profile.
type agentAnalytics struct {
	AgentID        string           `json:"agent_id"`
	AgentName      string           `json:"agent_name"`
	Total          int64            `json:"total"`
	ByStatus       map[string]int64 `json:"by_status"`
	ByEngagement   map[string]int64 `json:"by_engagement"`
	Escalations    int64            `json:"escalations"`
	EscalationRate float64          `json:"escalation_rate"`
}

// escalationLevels are the engagement levels that count as an escalation away
// from automated assistant guidance toward human attention (FR73). probe,
// assistant, and question are non-escalating; review and consultancy are the
// human-attention tiers.
var escalationLevels = map[string]bool{"review": true, "consultancy": true}

// escalationStats sums escalating interactions and the rate over the total.
// Pure — unit-tested without a DB. Rate is 0 when total is 0.
func escalationStats(byEngagement map[string]int64) (escalations, total int64, rate float64) {
	for level, n := range byEngagement {
		total += n
		if escalationLevels[level] {
			escalations += n
		}
	}
	if total > 0 {
		rate = float64(escalations) / float64(total)
	}
	return escalations, total, rate
}

// buildAgentAnalyticsQuery returns SQL + positional args for per-(agent,
// engagement, status) sums scoped to one collective, with optional since/to
// date bounds. Pure — no DB, no context — so it's unit-testable. collectiveID
// is required and is always the first WHERE condition for tenant scoping. v
// limits the agents to those the caller may see (visibility.go).
//
// Consent enforcement (FR75, ADR-0056): an agent whose owner has recorded an
// analytics opt-out (consent_preferences.processing_basis = 'analytics',
// granted=false) is excluded from this analytics surface. The NOT EXISTS
// subquery keys on the agent's owner via the agents join (a.owner_partner)
// because a per-agent analytics row is the agent owner's data being analysed
// (FR73 = "how are my agents doing"). usage_aggregates itself is never filtered
// — billing reads (/v1/usage, /v1/usage/distribution) operate under the mandatory
// service_delivery basis and must keep counting opted-out partners, so
// enforcement lives in this read-path only.
func buildAgentAnalyticsQuery(collectiveID string, v viewer, q map[string][]string) (string, []any) {
	conds := []string{"ua.collective_id = $1::uuid"}
	args := []any{collectiveID}
	add := func(cond string, value any) {
		args = append(args, value)
		conds = append(conds, strings.Replace(cond, "$?", "$"+itoa(len(args)), 1))
	}
	if s := first(q, "since"); s != "" {
		add("ua.period_day >= $?::date", s)
	}
	if s := first(q, "to"); s != "" {
		add("ua.period_day <= $?::date", s)
	}
	conds = append(conds, analyticsConsentFilter)
	// Withdrawal enforcement (FR74, ADR-0055): a withdrawn agent's interactions
	// are historical — excluded from this "active service usage" surface. NULL
	// passes for agents with no row (LEFT JOIN), preserving prior behaviour;
	// billing reads (/v1/usage, /v1/usage/distribution) are unaffected.
	conds = append(conds, "a.withdrawn_at IS NULL")
	conds, args = v.restrict(analyticsVisibility, conds, args)
	sql := `
		SELECT ua.agent_id::text, COALESCE(a.name,''), ua.engagement_level, ua.status,
		       SUM(ua.interaction_count)::bigint
		FROM usage_aggregates ua
		LEFT JOIN agents a ON a.id = ua.agent_id
		WHERE ` + strings.Join(conds, " AND ") + `
		GROUP BY ua.agent_id, a.name, ua.engagement_level, ua.status
		ORDER BY ua.agent_id
	`
	return sql, args
}

// analyticsConsentFilter excludes an agent whose owner has opted out of
// analytics processing (FR75, ADR-0056). Absence of a row means the opt-in
// default holds, so only an explicit granted=false suppresses the agent.
//
// It keys on a.owner_partner — the agent's *true* owner via the agents join —
// not ua.owner_partner, which the meter copies per-interaction (the actor who
// triggered the row, e.g. someone opening a review on another partner's agent).
// Because buildAgentAnalyticsQuery groups by ua.agent_id, a single foreign-actor
// row keyed on ua.owner_partner would leave the agent visible despite its
// owner's opt-out; keying on a.owner_partner suppresses the whole agent. This
// mirrors distribution.go's agent_owner attribution (a.owner_partner via the
// same agents join). Static SQL with no parameters — it carries no placeholder,
// so it appends cleanly after the dynamic since/to conditions without disturbing
// arg numbering.
const analyticsConsentFilter = `NOT EXISTS (
			SELECT 1 FROM consent_preferences cp
			WHERE cp.partner_id = a.owner_partner
			  AND cp.processing_basis = 'analytics'
			  AND cp.granted = false
		)`
