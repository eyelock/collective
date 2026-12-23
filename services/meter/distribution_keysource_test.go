package main

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The true-cost distribution buckets (partnerCostSQL) split spend by a hardcoded
// set of key_source values. If the DB CHECK on llm_usage.key_source ever gains a
// value that the buckets don't handle, rows with that source silently drop out of
// distribution while /v1/usage/cost still counts them — real money vanishes from
// the split with no error. These two tests fence both directions of that drift.

// migrationKeySources extracts the allowed key_source values from the CHECK
// constraint in the migrations, so the test tracks the real schema, not a copy.
func migrationKeySources(t *testing.T) []string {
	t.Helper()
	dir := filepath.Join("..", "..", "tools", "migrate", "migrations")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read migrations dir: %v", err)
	}
	// CHECK (key_source IN ('platform','collective','partner'))
	re := regexp.MustCompile(`(?is)key_source\s+IN\s*\(([^)]*)\)`)
	lit := regexp.MustCompile(`'([^']*)'`)
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		m := re.FindSubmatch(body)
		if m == nil {
			continue
		}
		var out []string
		for _, q := range lit.FindAllSubmatch(m[1], -1) {
			out = append(out, string(q[1]))
		}
		return out
	}
	t.Fatal("no key_source CHECK constraint found in any migration — did the schema move?")
	return nil
}

func sortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

// TestDistributionKeySourcesMatchMigration: the canonical bucket set equals the
// DB CHECK set. Add a key_source to the schema → this fails until the buckets
// (and computeDistribution's markup) handle it.
func TestDistributionKeySourcesMatchMigration(t *testing.T) {
	want := sortedCopy(migrationKeySources(t))
	got := sortedCopy(distributionKeySources)
	if strings.Join(want, ",") != strings.Join(got, ",") {
		t.Fatalf("key_source drift: migration CHECK = %v, distribution buckets = %v — "+
			"add the new source to distributionKeySources, the partnerCostSQL buckets, and "+
			"computeDistribution's markup before it can ship", want, got)
	}
}

// TestPartnerCostSQLOnlyKnownKeySources: the generated SQL must not reference any
// key_source literal outside the canonical set (a typo'd or stale literal would
// bucket nothing and silently drop that spend).
func TestPartnerCostSQLOnlyKnownKeySources(t *testing.T) {
	known := map[string]bool{}
	for _, ks := range distributionKeySources {
		known[ks] = true
	}
	re := regexp.MustCompile(`key_source\s*=\s*'([^']*)'`)
	for _, method := range []string{"agent_owner", "usage_proportional", "even"} {
		for _, m := range re.FindAllStringSubmatch(partnerCostSQL(method), -1) {
			if !known[m[1]] {
				t.Errorf("partnerCostSQL(%q) references unknown key_source %q", method, m[1])
			}
		}
		// Every known source must appear, or its bucket is missing.
		sql := partnerCostSQL(method)
		for ks := range known {
			if !strings.Contains(sql, "key_source = '"+ks+"'") {
				t.Errorf("partnerCostSQL(%q) has no bucket for key_source %q", method, ks)
			}
		}
	}
}
