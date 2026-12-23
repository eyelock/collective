package main

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSummarizeAnalytics(t *testing.T) {
	t.Run("empty has zero rate, no divide-by-zero", func(t *testing.T) {
		got := summarizeAnalytics(nil)
		if got.Agents != 0 || got.Interactions != 0 || got.EscalationRate != 0 {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("sums volume + escalations and computes rate", func(t *testing.T) {
		got := summarizeAnalytics([]AgentAnalytics{
			{Total: 10, Escalations: 2},
			{Total: 30, Escalations: 8},
		})
		if got.Agents != 2 || got.Interactions != 40 || got.Escalations != 10 {
			t.Fatalf("got %+v", got)
		}
		if math.Abs(got.EscalationRate-0.25) > 1e-9 {
			t.Fatalf("rate = %v, want 0.25", got.EscalationRate)
		}
		if got.EscalationPct() != "25.0%" {
			t.Fatalf("pct = %q", got.EscalationPct())
		}
	})
}

func TestFetchAgentAnalytics(t *testing.T) {
	t.Run("decodes per-agent rows", func(t *testing.T) {
		meter := newFake()
		meter.on(http.MethodGet, "/v1/analytics/agents", http.StatusOK,
			`{"agents":[{"agent_id":"a1","agent_name":"Bot","total":10,"by_status":{"ok":8},"by_engagement":{"assistant":7},"escalations":3,"escalation_rate":0.3}]}`)
		s := newTestServer(t, nil, nil, meter)
		rows, err := s.fetchAgentAnalytics(context.Background(), testSession())
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if len(rows) != 1 || rows[0].AgentName != "Bot" || rows[0].EscalationPct() != "30.0%" {
			t.Fatalf("rows = %+v", rows)
		}
	})
	t.Run("meter non-200 surfaces an error", func(t *testing.T) {
		meter := newFake()
		meter.on(http.MethodGet, "/v1/analytics/agents", http.StatusInternalServerError, "boom")
		s := newTestServer(t, nil, nil, meter)
		if _, err := s.fetchAgentAnalytics(context.Background(), testSession()); err == nil {
			t.Fatal("expected an error on meter 500")
		}
	})
}

// /analytics is retired: the collective analytics table now lives on the Admin
// console's Analytics tab. The old URL redirects there.
func TestHandleAnalyticsRedirect(t *testing.T) {
	s := &server{}
	rec := httptest.NewRecorder()
	s.handleAnalyticsRedirect(rec, httptest.NewRequest(http.MethodGet, "/analytics", nil))
	if rec.Code != http.StatusMovedPermanently {
		t.Fatalf("code = %d, want 301", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/admin#analytics" {
		t.Fatalf("Location = %q, want /admin#analytics", loc)
	}
}
