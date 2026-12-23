package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFindingOrphans(t *testing.T) {
	f := Finding{Violations: 7, CrossTenant: 2}
	if f.Orphans() != 5 {
		t.Fatalf("Orphans() = %d, want 5", f.Orphans())
	}
}

func TestReportRelationshipsWithCrossTenant(t *testing.T) {
	r := Report{Findings: []Finding{
		{CrossTenant: 3},
		{CrossTenant: 0},
		{CrossTenant: 1},
	}}
	if got := r.RelationshipsWithCrossTenant(); got != 2 {
		t.Fatalf("RelationshipsWithCrossTenant() = %d, want 2", got)
	}
}

func cleanReport() Report {
	return Report{
		DatabaseLabel: "localhost:5432/collective",
		GeneratedAt:   "2026-06-05T00:00:00Z",
		Relationships: 3,
		SampleCap:     5,
		Findings: []Finding{
			{Relationship: Relationship{ChildTable: "a", ChildCol: "p", ParentTable: "b"}},
		},
	}
}

func TestRenderTextClean(t *testing.T) {
	out := RenderText(cleanReport())
	if !strings.Contains(out, "VERDICT: PASS — 0 violations") {
		t.Errorf("clean report should show full PASS verdict, got:\n%s", out)
	}
	if !strings.Contains(out, "All 3 relationships clean") {
		t.Errorf("clean report should state all clean, got:\n%s", out)
	}
}

func TestRenderTextOrphansOnlyPasses(t *testing.T) {
	r := cleanReport()
	r.ViolationsTotal = 4
	r.Findings = []Finding{{
		Relationship:       Relationship{ChildTable: "questions", ChildCol: "agent_id", ParentTable: "agents"},
		Violations:         4,
		CrossTenant:        0,
		SampleViolationIDs: []string{"id1", "id2"},
	}}
	out := RenderText(r)
	if !strings.Contains(out, "PASS (gate green)") {
		t.Errorf("orphans-only should still PASS the gate, got:\n%s", out)
	}
	if !strings.Contains(out, "questions.agent_id → agents") {
		t.Errorf("table should show the relationship label, got:\n%s", out)
	}
	if !strings.Contains(out, "violating child ids") {
		t.Errorf("samples should appear, got:\n%s", out)
	}
}

func TestRenderTextCrossTenantFails(t *testing.T) {
	r := cleanReport()
	r.ViolationsTotal = 2
	r.CrossTenantTotal = 2
	r.Findings = []Finding{{
		Relationship:         Relationship{ChildTable: "agent_acls", ChildCol: "agent_id", ParentTable: "agents"},
		Violations:           2,
		CrossTenant:          2,
		SampleCrossTenantIDs: []string{"x1", "x2"},
	}}
	out := RenderText(r)
	if !strings.Contains(out, "VERDICT: FAIL") {
		t.Errorf("cross-tenant should FAIL the verdict, got:\n%s", out)
	}
	if !strings.Contains(out, "MUST NOT be applied") {
		t.Errorf("FAIL should warn against applying, got:\n%s", out)
	}
	if !strings.Contains(out, "***") {
		t.Errorf("cross-tenant count should be visually flagged with ***, got:\n%s", out)
	}
	if !strings.Contains(out, "cross-tenant child ids") {
		t.Errorf("cross-tenant samples should appear, got:\n%s", out)
	}
}

func TestWriteJSONRoundTrip(t *testing.T) {
	r := cleanReport()
	r.CrossTenantTotal = 1
	path := filepath.Join(t.TempDir(), "report.json")
	if err := WriteJSON(path, r); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	var got Report
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.CrossTenantTotal != 1 || got.DatabaseLabel != r.DatabaseLabel {
		t.Fatalf("round-trip mismatch: %+v", got)
	}
	if !strings.HasSuffix(string(data), "\n") {
		t.Errorf("JSON file should end with a newline")
	}
}
