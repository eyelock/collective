package main

import (
	"strings"
	"testing"
)

func TestSearchTokens(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{"single word unchanged", "music", []string{"music"}},
		{"multi-word, no stopwords", "uplifting music", []string{"uplifting", "music"}},
		{"stopwords stripped", "help me write better", []string{"help", "write", "better"}},
		{"pure stopwords yields empty", "the a of", []string{}},
		{"blank yields empty", "   ", []string{}},
		{"mixed case folds", "Uplifting MUSIC", []string{"uplifting", "music"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := searchTokens(tc.in)
			if len(got) != len(tc.want) {
				t.Fatalf("searchTokens(%q) = %v, want %v", tc.in, got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("searchTokens(%q)[%d] = %q, want %q", tc.in, i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestAgentSearchClause(t *testing.T) {
	t.Run("empty query yields unsatisfiable FALSE, no args appended", func(t *testing.T) {
		// Callers already special-case a genuinely blank q before reaching
		// this function in practice; this exercises the function directly to
		// confirm it degrades safely (no agents match) rather than matching
		// every agent, since it can't tell blank input apart from
		// stopword-only input once tokenised.
		args := []any{"cid"}
		clause, out := agentSearchClause("", args)
		if clause != "FALSE" {
			t.Fatalf("clause = %q, want FALSE", clause)
		}
		if len(out) != 1 {
			t.Fatalf("args = %v, want unchanged", out)
		}
	})

	t.Run("single word unchanged shape", func(t *testing.T) {
		args := []any{"cid"}
		clause, out := agentSearchClause("music", args)
		want := "(a.name ILIKE $2 OR a.description ILIKE $2)"
		if clause != want {
			t.Fatalf("clause = %q, want %q", clause, want)
		}
		if len(out) != 2 || out[1] != "%music%" {
			t.Fatalf("args = %v", out)
		}
	})

	t.Run("multi-word ANDs each token, injection-safe parameterisation", func(t *testing.T) {
		args := []any{"cid"}
		clause, out := agentSearchClause("uplifting music", args)
		want := "(a.name ILIKE $2 OR a.description ILIKE $2) AND (a.name ILIKE $3 OR a.description ILIKE $3)"
		if clause != want {
			t.Fatalf("clause = %q, want %q", clause, want)
		}
		if len(out) != 3 || out[1] != "%uplifting%" || out[2] != "%music%" {
			t.Fatalf("args = %v", out)
		}
		// The query text itself never appears in the clause — only placeholder
		// numbers — so a malicious q (e.g. containing "; DROP TABLE") can only
		// ever land as bound parameter values, never as SQL syntax spliced into
		// the clause string.
		mal := "'; DROP TABLE agents; --"
		args2 := []any{"cid"}
		clause2, out2 := agentSearchClause(mal, args2)
		if clause2 == "TRUE" {
			t.Fatalf("expected a real clause for a non-empty query")
		}
		for _, r := range []string{"'", ";", "DROP", "--"} {
			if strings.Contains(clause2, r) {
				t.Fatalf("clause must never embed raw query text, found %q in %q", r, clause2)
			}
		}
		if len(out2) != len(args2)+len(searchTokens(mal)) {
			t.Fatalf("expected one bound pattern per token, args = %v", out2)
		}
	})

	t.Run("no-match token set still yields a real (unsatisfiable) clause, not TRUE", func(t *testing.T) {
		args := []any{"cid"}
		clause, _ := agentSearchClause("quantum basket weaving", args)
		if clause == "TRUE" {
			t.Fatalf("a real multi-word query must never degrade to TRUE")
		}
	})

	t.Run("stopword-only query yields unsatisfiable FALSE, not a full-collection match", func(t *testing.T) {
		// "the a of" strips to zero tokens, same as a blank query. It must
		// report "no agents match" (FALSE) rather than "match everything"
		// (TRUE): the latter would both flood the /v1/agents?q= admin-console
		// listing and wrongly report the discover query as served to the
		// demand-signal pipeline, when in fact it carried no matching signal
		// at all.
		args := []any{"cid"}
		clause, out := agentSearchClause("the a of", args)
		if clause != "FALSE" {
			t.Fatalf("clause = %q, want FALSE", clause)
		}
		if len(out) != 1 {
			t.Fatalf("args = %v, want unchanged (no bound args for an unsatisfiable clause)", out)
		}
	})
}
