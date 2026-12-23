// Per-agent interaction analytics — Phase 3 #5 (FR73), now an Admin tab.
//
// Collective analytics is collective oversight, so it lives on the Admin console
// as the "Analytics" tab (admin is already collective.admin-gated). The old
//
//	GET /analytics
//
// URL redirects to /admin#analytics. The read (meter /v1/analytics/agents,
// ADR-0040 — the meter scopes by the forwarded JWT's collective) is loaded
// best-effort into the admin render.
//
// Latency percentiles and per-agent "common topics" are deferred (ADR-0040):
// the former needs a duration_ms write-path, the latter probe-candidate
// instrumentation. Neither is faked here.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/eyelock/collective/libs/svcclient"
)

// AgentAnalytics mirrors the meter's per-agent rollup row.
type AgentAnalytics struct {
	AgentID        string           `json:"agent_id"`
	AgentName      string           `json:"agent_name"`
	Total          int64            `json:"total"`
	ByStatus       map[string]int64 `json:"by_status"`
	ByEngagement   map[string]int64 `json:"by_engagement"`
	Escalations    int64            `json:"escalations"`
	EscalationRate float64          `json:"escalation_rate"`
}

// EscalationPct renders the rate as a one-decimal percentage for the template.
func (a AgentAnalytics) EscalationPct() string { return fmt.Sprintf("%.1f%%", a.EscalationRate*100) }

// AnalyticsTotals is the collective-wide summary strip above the per-agent table.
type AnalyticsTotals struct {
	Agents         int
	Interactions   int64
	Escalations    int64
	EscalationRate float64
}

func (t AnalyticsTotals) EscalationPct() string { return fmt.Sprintf("%.1f%%", t.EscalationRate*100) }

// summarizeAnalytics rolls per-agent rows into the totals strip. Pure —
// unit-tested without the meter.
func summarizeAnalytics(agents []AgentAnalytics) AnalyticsTotals {
	t := AnalyticsTotals{Agents: len(agents)}
	for _, a := range agents {
		t.Interactions += a.Total
		t.Escalations += a.Escalations
	}
	if t.Interactions > 0 {
		t.EscalationRate = float64(t.Escalations) / float64(t.Interactions)
	}
	return t
}

// handleAnalyticsRedirect keeps the retired /analytics URL alive as a
// muscle-memory redirect to the Admin console's Analytics tab (the analytics
// table is collective oversight and now lives there).
func (s *server) handleAnalyticsRedirect(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/admin#analytics", http.StatusMovedPermanently)
}

// fetchAgentAnalytics calls the meter and decodes the per-agent rows.
func (s *server) fetchAgentAnalytics(ctx context.Context, sess *session) ([]AgentAnalytics, error) {
	body, status, err := s.meterCall(ctx, http.MethodGet, "/v1/analytics/agents", nil, svcclient.Identity{Bearer: sess.AccessToken})
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("meter HTTP %d: %s", status, string(body))
	}
	var wrap struct {
		Agents []AgentAnalytics `json:"agents"`
	}
	if err := json.Unmarshal(body, &wrap); err != nil {
		return nil, err
	}
	return wrap.Agents, nil
}
