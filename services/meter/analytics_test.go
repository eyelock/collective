package main

import (
	"math"
	"strings"
	"testing"
)

func TestEscalationStats(t *testing.T) {
	cases := []struct {
		name      string
		byLevel   map[string]int64
		wantEsc   int64
		wantTotal int64
		wantRate  float64
	}{
		{"empty is zero, no divide-by-zero", map[string]int64{}, 0, 0, 0},
		{"all assistant, no escalation", map[string]int64{"assistant": 10}, 0, 10, 0},
		{"review + consultancy both count", map[string]int64{"assistant": 6, "review": 3, "consultancy": 1}, 4, 10, 0.4},
		{"probe and question never escalate", map[string]int64{"probe": 5, "question": 5}, 0, 10, 0},
		{"all escalated", map[string]int64{"review": 2, "consultancy": 2}, 4, 4, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			esc, total, rate := escalationStats(c.byLevel)
			if esc != c.wantEsc || total != c.wantTotal {
				t.Errorf("esc=%d total=%d, want esc=%d total=%d", esc, total, c.wantEsc, c.wantTotal)
			}
			if math.Abs(rate-c.wantRate) > 1e-9 {
				t.Errorf("rate=%v, want %v", rate, c.wantRate)
			}
		})
	}
}

func TestBuildAgentAnalyticsQuery(t *testing.T) {
	const cid = "c0"

	t.Run("base query scopes by collective and groups by agent/level/status", func(t *testing.T) {
		sql, args := buildAgentAnalyticsQuery(cid, viewer{admin: true}, map[string][]string{})
		for _, frag := range []string{
			"FROM usage_aggregates ua",
			"ua.collective_id = $1::uuid",
			"GROUP BY ua.agent_id, a.name, ua.engagement_level, ua.status",
		} {
			if !strings.Contains(sql, frag) {
				t.Errorf("sql missing %q:\n%s", frag, sql)
			}
		}
		if len(args) != 1 || args[0] != cid {
			t.Errorf("args = %v, want [%q]", args, cid)
		}
	})

	t.Run("since/to add ordered placeholders", func(t *testing.T) {
		sql, args := buildAgentAnalyticsQuery(cid, viewer{admin: true}, map[string][]string{
			"since": {"2026-01-01"},
			"to":    {"2026-12-31"},
		})
		if len(args) != 3 {
			t.Fatalf("args = %d, want 3 (%v)", len(args), args)
		}
		for _, ph := range []string{"$2::date", "$3::date"} {
			if !strings.Contains(sql, ph) {
				t.Errorf("sql missing placeholder %s:\n%s", ph, sql)
			}
		}
	})

	// FR75 / ADR-0056: the analytics surface excludes agents whose *owner* has an
	// explicit analytics opt-out. The data subject is the agent's true owner, so
	// the filter keys on a.owner_partner (the agents join) — NOT ua.owner_partner,
	// which the meter copies per-interaction (the actor who triggered the row). A
	// single foreign-actor row keyed on ua.owner_partner defeats suppression under
	// the GROUP BY ua.agent_id. The filter must be present on every shape, key on
	// a.owner_partner, match granted=false, and carry no placeholder (so it never
	// disturbs the since/to arg numbering).
	t.Run("consent opt-out filter keys on the agent owner on every query shape", func(t *testing.T) {
		for _, q := range []map[string][]string{
			{},
			{"since": {"2026-01-01"}},
			{"since": {"2026-01-01"}, "to": {"2026-12-31"}},
		} {
			sql, args := buildAgentAnalyticsQuery(cid, viewer{admin: true}, q)
			for _, frag := range []string{
				"NOT EXISTS (",
				"FROM consent_preferences cp",
				"cp.partner_id = a.owner_partner",
				"cp.processing_basis = 'analytics'",
				"cp.granted = false",
			} {
				if !strings.Contains(sql, frag) {
					t.Errorf("q=%v sql missing %q:\n%s", q, frag, sql)
				}
			}
			// Suppression must NOT key on the per-interaction owner copied into
			// usage_aggregates — that row is the triggering actor, not the agent's
			// owner, and one foreign-actor row would defeat the opt-out (T35.13).
			if strings.Contains(sql, "cp.partner_id = ua.owner_partner") {
				t.Errorf("q=%v consent filter must key on a.owner_partner, not ua.owner_partner:\n%s", q, sql)
			}
			// The filter is static SQL — it must not add a positional arg.
			wantArgs := 1 + len(q)
			if len(args) != wantArgs {
				t.Errorf("q=%v args = %d, want %d (consent filter must be placeholder-free)", q, len(args), wantArgs)
			}
		}
	})

	// FR74 / ADR-0055: a withdrawn agent's aggregates are historical, not active
	// service usage — excluded on every query shape. Placeholder-free so the
	// since/to arg numbering is undisturbed; NULL (no agents row) passes.
	t.Run("withdrawn agents are excluded on every query shape", func(t *testing.T) {
		for _, q := range []map[string][]string{
			{},
			{"since": {"2026-01-01"}},
			{"since": {"2026-01-01"}, "to": {"2026-12-31"}},
		} {
			sql, args := buildAgentAnalyticsQuery(cid, viewer{admin: true}, q)
			if !strings.Contains(sql, "a.withdrawn_at IS NULL") {
				t.Errorf("q=%v sql missing withdrawn filter:\n%s", q, sql)
			}
			if len(args) != 1+len(q) {
				t.Errorf("q=%v args = %d, want %d (withdrawn filter must be placeholder-free)", q, len(args), 1+len(q))
			}
		}
	})
}
