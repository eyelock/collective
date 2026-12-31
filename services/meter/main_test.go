package main

import (
	"reflect"
	"strings"
	"testing"
)

// TestItoa pins the tiny stdlib-free integer-to-string helper. If we ever swap
// it for strconv.Itoa, this test still acts as a sanity check on the
// invariants the SQL placeholder logic relies on.
func TestItoa(t *testing.T) {
	cases := map[int]string{
		0:  "0",
		1:  "1",
		9:  "9",
		10: "10",
		42: "42",
		99: "99",
	}
	for in, want := range cases {
		if got := itoa(in); got != want {
			t.Errorf("itoa(%d) = %q, want %q", in, got, want)
		}
	}
}

// TestFirst pins the small map[string][]string accessor used by the query
// builder. Edge cases that matter: missing key, present but empty, whitespace.
func TestFirst(t *testing.T) {
	q := map[string][]string{
		"a": {"1"},
		"b": {"  2 "}, // whitespace should be trimmed
		"c": {""},
		"d": {"x", "y"}, // only first value used
	}
	if got := first(q, "a"); got != "1" {
		t.Errorf("first(a) = %q, want %q", got, "1")
	}
	if got := first(q, "b"); got != "2" {
		t.Errorf("first(b) = %q, want %q", got, "2")
	}
	if got := first(q, "c"); got != "" {
		t.Errorf("first(c) = %q, want %q", got, "")
	}
	if got := first(q, "d"); got != "x" {
		t.Errorf("first(d) = %q, want %q", got, "x")
	}
	if got := first(q, "missing"); got != "" {
		t.Errorf("first(missing) = %q, want %q", got, "")
	}
}

// TestBuildUsageQuery covers every meaningful filter combination plus the
// "no filters" case. The shape we care about:
//   - empty filters → no WHERE clause, no args
//   - one filter → exactly one positional arg, $1 in the right place
//   - many filters → all conditions ANDed, args in declaration order
func TestBuildUsageQuery(t *testing.T) {
	cases := []struct {
		name        string
		q           map[string][]string
		wantSQLNeed []string // substrings expected to be present in the SQL
		wantArgs    []any
		wantNoWhere bool
	}{
		{
			name:        "no filters",
			q:           map[string][]string{},
			wantSQLNeed: []string{"FROM usage_aggregates", "ORDER BY ua.period_day DESC", "LIMIT $2", "WHERE ua.collective_id = $1::uuid"},
			wantArgs:    []any{"cid", 51, 0}, // limit+1=51, offset=0
		},
		{
			name: "partner only",
			q:    map[string][]string{"partner": {"00000000-0000-0000-0000-000000000001"}},
			wantSQLNeed: []string{
				"ua.collective_id = $1::uuid",
				"ua.caller_partner = $2::uuid",
			},
			wantArgs: []any{"cid", "00000000-0000-0000-0000-000000000001", 51, 0},
		},
		{
			name: "agent only",
			q:    map[string][]string{"agent": {"10000000-0000-0000-0000-000000000002"}},
			wantSQLNeed: []string{
				"ua.collective_id = $1::uuid",
				"ua.agent_id = $2::uuid",
			},
			wantArgs: []any{"cid", "10000000-0000-0000-0000-000000000002", 51, 0},
		},
		{
			name: "since only",
			q:    map[string][]string{"since": {"2026-05-19"}},
			wantSQLNeed: []string{
				"ua.collective_id = $1::uuid",
				"ua.period_day >= $2::date",
			},
			wantArgs: []any{"cid", "2026-05-19", 51, 0},
		},
		{
			name: "status only",
			q:    map[string][]string{"status": {"denied:open deny"}},
			wantSQLNeed: []string{
				"ua.collective_id = $1::uuid",
				"ua.status = $2",
			},
			wantArgs: []any{"cid", "denied:open deny", 51, 0},
		},
		{
			name: "all four filters — args in declaration order",
			q: map[string][]string{
				"partner": {"p-uuid"},
				"agent":   {"a-uuid"},
				"since":   {"2026-01-01"},
				"status":  {"ok"},
			},
			wantSQLNeed: []string{
				"ua.collective_id = $1::uuid",
				"ua.caller_partner = $2::uuid",
				"ua.agent_id = $3::uuid",
				"ua.period_day >= $4::date",
				"ua.status = $5",
				" AND ",
			},
			wantArgs: []any{"cid", "p-uuid", "a-uuid", "2026-01-01", "ok", 51, 0},
		},
		{
			name: "empty values are skipped — collective scope still applies",
			q: map[string][]string{
				"partner": {""},
				"status":  {"   "}, // whitespace-only → trimmed → empty
			},
			wantSQLNeed: []string{"ua.collective_id = $1::uuid"},
			wantArgs:    []any{"cid", 51, 0},
		},
		{
			name: "unknown filters are ignored",
			q: map[string][]string{
				"partner":      {"p-uuid"},
				"undocumented": {"hostile"},
				"DROP TABLE":   {"users"},
			},
			wantSQLNeed: []string{"ua.collective_id = $1::uuid", "ua.caller_partner = $2::uuid"},
			wantArgs:    []any{"cid", "p-uuid", 51, 0},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			gotSQL, gotArgs := buildUsageQuery("cid", viewer{admin: true}, c.q)

			if c.wantNoWhere && strings.Contains(gotSQL, "WHERE") {
				t.Errorf("expected no WHERE clause, got SQL:\n%s", gotSQL)
			}

			for _, need := range c.wantSQLNeed {
				if !strings.Contains(gotSQL, need) {
					t.Errorf("expected SQL to contain %q, got:\n%s", need, gotSQL)
				}
			}

			if !reflect.DeepEqual(gotArgs, c.wantArgs) {
				t.Errorf("args mismatch:\n got  %v\n want %v", gotArgs, c.wantArgs)
			}
		})
	}
}

// TestBuildUsageQuery_PlaceholderShape pins a specific anti-regression: the
// placeholder counter is per-arg, not per-condition. With collective_id as $1,
// the four user filters are $2..$5.
func TestBuildUsageQuery_PlaceholderShape(t *testing.T) {
	q := map[string][]string{
		"partner": {"a"},
		"agent":   {"b"},
		"since":   {"c"},
		"status":  {"d"},
	}
	sql, _ := buildUsageQuery("cid", viewer{admin: true}, q)
	// $1...$5 are filter conditions; $6 is limit+1, $7 is offset.
	for i, p := range []string{"$1::uuid", "$2::uuid", "$3::uuid", "$4::date", "$5", "$6", "$7"} {
		if !strings.Contains(sql, p) {
			t.Errorf("missing placeholder %q (filter index %d)\nSQL:\n%s", p, i, sql)
		}
	}
	if strings.Contains(sql, "$8") {
		t.Errorf("unexpected $8 placeholder in SQL:\n%s", sql)
	}
}

// TestBuildUsageQuery_ToFilter pins the "to" date-range filter — the one
// branch not exercised by the cases above.
func TestBuildUsageQuery_ToFilter(t *testing.T) {
	q := map[string][]string{"to": {"2026-05-31"}}
	sql, args := buildUsageQuery("cid", viewer{admin: true}, q)
	if !strings.Contains(sql, "ua.period_day <= $2::date") {
		t.Errorf("expected 'to' filter in SQL, got:\n%s", sql)
	}
	// buildUsageQuery always appends limit+1 and offset as the final two args.
	if len(args) != 4 || args[1] != "2026-05-31" {
		t.Errorf("args = %v, want [cid 2026-05-31 <limit+1> <offset>]", args)
	}
}
