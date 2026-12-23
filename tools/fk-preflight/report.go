package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// report.go — PURE report rendering (text) + JSON serialization. RenderText
// takes a fully-computed Report and returns the human-readable string, so it is
// unit-tested with hand-built Reports and no database.

// RenderText formats the Report as the human-readable stdout report.
func RenderText(r Report) string {
	var b strings.Builder

	b.WriteString("ADR-0067 composite-FK preflight (READ-ONLY)\n")
	b.WriteString("===========================================\n")
	fmt.Fprintf(&b, "database:       %s\n", r.DatabaseLabel)
	fmt.Fprintf(&b, "generated:      %s\n", r.GeneratedAt)
	fmt.Fprintf(&b, "relationships:  %d composite (collective_id, parent_col) FKs in scope\n", r.Relationships)
	fmt.Fprintf(&b, "sample cap:     %d ids per relationship\n", r.SampleCap)
	b.WriteString("\n")

	// Gate verdict up top — the one number that decides apply/don't-apply.
	if r.CrossTenantTotal > 0 {
		fmt.Fprintf(&b, "VERDICT: FAIL — %d CROSS-TENANT anomalies in %d relationships.\n",
			r.CrossTenantTotal, r.RelationshipsWithCrossTenant())
		b.WriteString("         ADR-0067 MUST NOT be applied until these are resolved.\n")
	} else if r.ViolationsTotal > 0 {
		fmt.Fprintf(&b, "VERDICT: PASS (gate green) — 0 cross-tenant anomalies; %d orphan FK rows noted below.\n", r.ViolationsTotal)
		b.WriteString("         Orphans are data hygiene, not a tenant breach — review, then ADR-0067 may apply.\n")
	} else {
		b.WriteString("VERDICT: PASS — 0 violations of any kind. ADR-0067 applies cleanly.\n")
	}
	b.WriteString("\n")

	// Per-relationship table — only rows with violations, to keep it readable;
	// the full set (including clean) is in the JSON.
	viol := r.FindingsWithViolations()
	if len(viol) == 0 {
		fmt.Fprintf(&b, "All %d relationships clean — no violating rows.\n", r.Relationships)
		return b.String()
	}

	b.WriteString("Relationships with violating rows:\n\n")
	b.WriteString(table(viol))
	return b.String()
}

// table renders the per-relationship findings as a fixed-width text table.
func table(fs []Finding) string {
	const (
		hChild = "CHILD.col → PARENT"
		hViol  = "VIOLATIONS"
		hOrph  = "ORPHAN"
		hXT    = "CROSS-TENANT"
	)
	// Compute the relationship-label column width.
	labels := make([]string, len(fs))
	w := len(hChild)
	for i, f := range fs {
		labels[i] = fmt.Sprintf("%s.%s → %s", f.ChildTable, f.ChildCol, f.ParentTable)
		if len(labels[i]) > w {
			w = len(labels[i])
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%-*s  %10s  %7s  %12s\n", w, hChild, hViol, hOrph, hXT)
	fmt.Fprintf(&b, "%s  %s  %s  %s\n", dashes(w), dashes(10), dashes(7), dashes(12))
	for i, f := range fs {
		xt := fmt.Sprintf("%d", f.CrossTenant)
		if f.CrossTenant > 0 {
			xt = "*** " + xt // make the dangerous column impossible to miss
		}
		fmt.Fprintf(&b, "%-*s  %10d  %7d  %12s\n", w, labels[i], f.Violations, f.Orphans(), xt)
	}

	// Sample ids beneath the table, only where present.
	b.WriteString("\n")
	for i, f := range fs {
		if len(f.SampleViolationIDs) == 0 && len(f.SampleCrossTenantIDs) == 0 {
			continue
		}
		fmt.Fprintf(&b, "%s:\n", labels[i])
		if len(f.SampleCrossTenantIDs) > 0 {
			fmt.Fprintf(&b, "    cross-tenant child ids (cap %d): %s\n", len(f.SampleCrossTenantIDs), strings.Join(f.SampleCrossTenantIDs, ", "))
		}
		if len(f.SampleViolationIDs) > 0 {
			fmt.Fprintf(&b, "    violating child ids   (cap %d): %s\n", len(f.SampleViolationIDs), strings.Join(f.SampleViolationIDs, ", "))
		}
	}
	return b.String()
}

func dashes(n int) string { return strings.Repeat("-", n) }

// WriteJSON serializes the Report to path as indented JSON. The only write this
// tool performs is this local file — never to the database.
func WriteJSON(path string, r Report) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}
