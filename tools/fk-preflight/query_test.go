package main

import (
	"strings"
	"testing"
)

func sampleRel() Relationship {
	return Relationship{
		Constraint:  "agent_acls_agent_id_fkey",
		ChildTable:  "agent_acls",
		ChildCol:    "agent_id",
		ParentTable: "agents",
		TenantCol:   "collective_id",
	}
}

func TestQuoteIdent(t *testing.T) {
	if got := quoteIdent("agents"); got != `"agents"` {
		t.Fatalf("quoteIdent(agents) = %q, want %q", got, `"agents"`)
	}
}

func TestQuoteIdentRejectsEmbeddedQuote(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic on identifier containing a double-quote")
		}
	}()
	_ = quoteIdent(`ag"ents`)
}

// The violations query must LEFT JOIN on BOTH tenant and id, exclude NULL FKs
// (MATCH SIMPLE), and key the orphan test off a NULL parent id.
func TestViolationsQuery(t *testing.T) {
	q := violationsQuery(sampleRel())
	for _, want := range []string{
		"SELECT count(*)",
		`FROM "agent_acls" c`,
		`LEFT JOIN "agents" p`,
		`p."collective_id" = c."collective_id"`,
		`p."id" = c."agent_id"`,
		`c."agent_id" IS NOT NULL`,
		`p."id" IS NULL`,
	} {
		if !strings.Contains(q, want) {
			t.Errorf("violations query missing %q\ngot: %s", want, q)
		}
	}
	if strings.Contains(strings.ToUpper(q), "UPDATE") || strings.Contains(strings.ToUpper(q), "DELETE") {
		t.Errorf("violations query is not read-only: %s", q)
	}
}

// The cross-tenant query must join on id ALONE and keep rows where the
// collectives disagree — that is the breach the single-column FK allows.
func TestCrossTenantQuery(t *testing.T) {
	q := crossTenantQuery(sampleRel())
	for _, want := range []string{
		"SELECT count(*)",
		`JOIN "agents" p ON p."id" = c."agent_id"`,
		`p."collective_id" <> c."collective_id"`,
		`c."agent_id" IS NOT NULL`,
	} {
		if !strings.Contains(q, want) {
			t.Errorf("cross-tenant query missing %q\ngot: %s", want, q)
		}
	}
	// Must NOT be a LEFT JOIN — a matching parent must exist for it to be
	// cross-tenant rather than a plain orphan.
	if strings.Contains(q, "LEFT JOIN") {
		t.Errorf("cross-tenant query should be an inner JOIN, got: %s", q)
	}
}

func TestCountSampleQuery(t *testing.T) {
	r := sampleRel()

	v := countSampleQuery(r, false)
	if !strings.HasPrefix(v, `SELECT c."id"::text `) {
		t.Errorf("violation sample should select child id, got: %s", v)
	}
	if !strings.Contains(v, "LIMIT 5") {
		t.Errorf("sample must be capped at %d, got: %s", sampleCap, v)
	}
	if !strings.Contains(v, `p."id" IS NULL`) {
		t.Errorf("violation sample should use the violations body, got: %s", v)
	}

	xt := countSampleQuery(r, true)
	if !strings.Contains(xt, `p."collective_id" <> c."collective_id"`) {
		t.Errorf("cross-tenant sample should use the cross-tenant body, got: %s", xt)
	}
	if !strings.Contains(xt, "ORDER BY") {
		t.Errorf("sample must be deterministically ordered, got: %s", xt)
	}
}

// sampleCap is the value the ADR brief fixes; lock it so a refactor can't drift it.
func TestSampleCapIsFive(t *testing.T) {
	if sampleCap != 5 {
		t.Fatalf("sampleCap = %d, want 5 (ADR brief)", sampleCap)
	}
}
