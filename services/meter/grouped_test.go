package main

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/libs/usagequery"
)

func TestBuildGroupedQuery(t *testing.T) {
	const cid = "c0"

	t.Run("no group_by returns empty", func(t *testing.T) {
		sql, args, gb := buildGroupedQuery(cid, viewer{admin: true}, map[string][]string{})
		if sql != "" || args != nil || gb != "" {
			t.Errorf("expected empty result, got sql=%q gb=%q", sql, gb)
		}
	})

	t.Run("unknown group_by falls back to empty", func(t *testing.T) {
		sql, _, gb := buildGroupedQuery(cid, viewer{admin: true}, map[string][]string{"group_by": {"galaxy"}})
		if sql != "" || gb != "" {
			t.Errorf("unknown group_by should yield empty, got sql=%q gb=%q", sql, gb)
		}
	})

	for _, gb := range []string{"agent", "caller", "owner", "day", "week", "month", "status", "collective"} {
		t.Run("group_by "+gb, func(t *testing.T) {
			sql, args, got := buildGroupedQuery(cid, viewer{admin: true}, map[string][]string{"group_by": {gb}})
			if got != gb {
				t.Errorf("groupBy = %q, want %q", got, gb)
			}
			if !strings.Contains(sql, "FROM usage_aggregates") || !strings.Contains(sql, "GROUP BY") {
				t.Errorf("sql missing expected clauses:\n%s", sql)
			}
			// collective_id is always the first bound arg.
			if len(args) != 1 || args[0] != cid {
				t.Errorf("args = %v, want [%q]", args, cid)
			}
		})
	}

	t.Run("filters add ordered placeholders", func(t *testing.T) {
		sql, args, _ := buildGroupedQuery(cid, viewer{admin: true}, map[string][]string{
			"group_by": {"agent"},
			"partner":  {"p-1"},
			"agent":    {"a-1"},
			"since":    {"2026-01-01"},
			"to":       {"2026-12-31"},
			"status":   {"ok"},
		})
		// 1 collective + 5 filters = 6 args, placeholders $1..$6 present.
		if len(args) != 6 {
			t.Fatalf("args = %d, want 6 (%v)", len(args), args)
		}
		for _, ph := range []string{"$1::uuid", "$2::uuid", "$3::uuid", "$4::date", "$5::date", "$6"} {
			if !strings.Contains(sql, ph) {
				t.Errorf("sql missing placeholder %s:\n%s", ph, sql)
			}
		}
	})
}

func TestWriteCSV(t *testing.T) {
	t.Run("grouped headers per mode", func(t *testing.T) {
		modes := map[string]string{
			"agent":      "agent_id,agent_name,interaction_count",
			"caller":     "caller_partner,caller_username,interaction_count",
			"owner":      "owner_partner,owner_username,interaction_count",
			"day":        "period_day,interaction_count",
			"week":       "week_start,interaction_count",
			"month":      "month_start,interaction_count",
			"status":     "status,interaction_count",
			"collective": "collective_id,interaction_count",
		}
		for mode, header := range modes {
			rec := httptest.NewRecorder()
			writeCSV(rec, nil, []groupedRow{{AgentID: "a", Period: "2026-05-18", CollectiveID: "c0", InteractionCount: 3}}, mode)
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
				t.Errorf("%s: content-type = %q", mode, ct)
			}
			if !strings.HasPrefix(rec.Body.String(), header) {
				t.Errorf("%s: body = %q, want header %q", mode, rec.Body.String(), header)
			}
		}
	})

	t.Run("granular fallback when no group_by", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeCSV(rec, []usageRow{{CallerUsername: "sam", AgentName: "joke", InteractionCount: 2}}, nil, "")
		body := rec.Body.String()
		if !strings.HasPrefix(body, "caller_partner,caller_username,agent_id,agent_name,period_day,status,interaction_count") {
			t.Errorf("granular header wrong: %q", body)
		}
		if !strings.Contains(body, "sam") || !strings.Contains(body, "joke") {
			t.Errorf("granular row not written: %q", body)
		}
		if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "usage.csv") {
			t.Errorf("content-disposition = %q", cd)
		}
	})
}

// The names callers send (libs/usagequery) are the names the query builders read.
func TestUsageQueriesFilterBySharedParameterNames(t *testing.T) {
	q := map[string][]string{usagequery.Partner: {"p1"}, usagequery.Agent: {"a1"}}
	granular, gargs := buildUsageQuery("c1", viewer{admin: true}, q)
	q[usagequery.GroupBy] = []string{"caller"}
	grouped, args, _ := buildGroupedQuery("c1", viewer{admin: true}, q)
	for name, got := range map[string]struct {
		sql  string
		args []any
	}{"granular": {granular, gargs}, "grouped": {grouped, args}} {
		for _, want := range []string{"ua.caller_partner = $2::uuid", "ua.agent_id = $3::uuid"} {
			if !strings.Contains(got.sql, want) {
				t.Errorf("%s: missing %q", name, want)
			}
		}
		if len(got.args) < 3 || got.args[1] != "p1" || got.args[2] != "a1" {
			t.Errorf("%s: args = %v", name, got.args)
		}
	}
}
