package main

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
)

// Relationship is one composite (collective_id, parent_col) -> parent(collective_id, id)
// foreign key that ADR-0067 introduces. The fields are everything the
// validation queries need; they come either from live introspection
// (introspectRelationships) or, in tests, are hand-built.
type Relationship struct {
	Constraint  string `json:"constraint"`   // FK constraint name (e.g. agent_acls_agent_id_fkey)
	ChildTable  string `json:"child_table"`  // table carrying the FK (e.g. agent_acls)
	ChildCol    string `json:"child_col"`    // the parent-referencing column (e.g. agent_id)
	ParentTable string `json:"parent_table"` // referenced parent (e.g. agents)
	TenantCol   string `json:"tenant_col"`   // the shared tenant column — always collective_id
}

// Finding is the result of validating one Relationship against live data.
type Finding struct {
	Relationship
	// Violations: child rows whose (collective_id, parent_col) pair has NO
	// matching parent row at all (orphan OR cross-tenant). The constraint would
	// reject every one of these.
	Violations int `json:"violations"`
	// CrossTenant: the security-relevant subset of Violations — the child's
	// parent_col DOES match a parent id, but that parent lives in a DIFFERENT
	// collective. These are real cross-tenant references the current
	// single-column FK silently allowed.
	CrossTenant int `json:"cross_tenant"`
	// SampleViolationIDs / SampleCrossTenantIDs: up to sampleCap child-row ids
	// for investigation. Capped so a large drift can't bloat the report.
	SampleViolationIDs   []string `json:"sample_violation_ids,omitempty"`
	SampleCrossTenantIDs []string `json:"sample_cross_tenant_ids,omitempty"`
}

// Orphans is the non-cross-tenant slice of Violations: child rows pointing at a
// parent id that does not exist anywhere. Under MATCH SIMPLE these are still
// constraint violations, but they are data-hygiene noise, not a tenant breach.
func (f Finding) Orphans() int { return f.Violations - f.CrossTenant }

// Report is the whole preflight outcome.
type Report struct {
	DatabaseLabel    string    `json:"database"`           // host/db for the header, never credentials
	GeneratedAt      string    `json:"generated_at"`       // RFC3339 UTC
	Relationships    int       `json:"relationships"`      // count checked
	ViolationsTotal  int       `json:"violations_total"`   // sum of Finding.Violations
	CrossTenantTotal int       `json:"cross_tenant_total"` // sum of Finding.CrossTenant — the gate
	Findings         []Finding `json:"findings"`           // every relationship, sorted, including clean ones
	SampleCap        int       `json:"sample_cap"`         // the id sample ceiling applied
}

// RelationshipsWithCrossTenant counts how many distinct relationships carry at
// least one cross-tenant anomaly.
func (r Report) RelationshipsWithCrossTenant() int {
	n := 0
	for _, f := range r.Findings {
		if f.CrossTenant > 0 {
			n++
		}
	}
	return n
}

// Findings with violations, for the human report's "interesting" section.
func (r Report) FindingsWithViolations() []Finding {
	var out []Finding
	for _, f := range r.Findings {
		if f.Violations > 0 {
			out = append(out, f)
		}
	}
	return out
}

// --- SQL seam (introspection + per-relationship validation) ---------------
//
// Everything below issues SELECTs only. No DDL, no DML, no LOCK, no advisory
// locks. We run in autocommit at the default READ COMMITTED isolation; each
// SELECT takes only the ACCESS SHARE lock Postgres takes for any read, released
// at statement end. Safe against a live/production database under load. Like
// every *_store.go SQL seam in this repo, integration coverage is owned by a
// live run / e2e, not unit tests (ADR-0030/0036); the pure query builder and
// report renderer below ARE unit-tested.

// Preflight introspects the in-scope composite FKs and validates each against
// live data, returning the full Report. Read-only throughout.
func Preflight(ctx context.Context, db *sql.DB) (Report, error) {
	rels, err := introspectRelationships(ctx, db)
	if err != nil {
		return Report{}, fmt.Errorf("introspect composite FKs: %w", err)
	}

	rep := Report{
		DatabaseLabel: databaseLabel(ctx, db),
		GeneratedAt:   nowUTC(),
		Relationships: len(rels),
		SampleCap:     sampleCap,
	}
	for _, rel := range rels {
		f, err := validate(ctx, db, rel)
		if err != nil {
			return Report{}, fmt.Errorf("validate %s: %w", rel.Constraint, err)
		}
		rep.Findings = append(rep.Findings, f)
		rep.ViolationsTotal += f.Violations
		rep.CrossTenantTotal += f.CrossTenant
	}
	return rep, nil
}

// introspectRelationshipsQuery is the read-only catalog query that derives the
// ADR-0067 target relationships from the LIVE schema. A relationship is any
// two-column foreign key whose first child column is the tenant column
// (collective_id) and whose first referenced parent column is also
// collective_id — i.e. exactly the composite (collective_id, parent_col) ->
// parent(collective_id, id) shape ADR-0067 standardises on. Reading the live
// schema (not a hand-list) makes the tool drift-proof: tables the ADR named but
// that were since retired (project_engagements, project_tasks) drop out
// automatically, and later adopters of the pattern (the Store spine #149:
// stores/store_items, contractor_cards) are picked up for free.
const introspectRelationshipsQuery = `
SELECT con.conname,
       child.relname  AS child_table,
       (SELECT attname FROM pg_attribute
          WHERE attrelid = con.conrelid AND attnum = con.conkey[2]) AS child_col,
       parent.relname AS parent_table,
       (SELECT attname FROM pg_attribute
          WHERE attrelid = con.conrelid AND attnum = con.conkey[1]) AS tenant_col
FROM pg_constraint con
JOIN pg_class child  ON child.oid  = con.conrelid
JOIN pg_class parent ON parent.oid = con.confrelid
WHERE con.contype = 'f'
  AND cardinality(con.conkey) = 2
  AND (SELECT attname FROM pg_attribute
         WHERE attrelid = con.conrelid AND attnum = con.conkey[1]) = 'collective_id'
  AND (SELECT attname FROM pg_attribute
         WHERE attrelid = con.confrelid AND attnum = con.confkey[1]) = 'collective_id'
ORDER BY child.relname, con.conname`

func introspectRelationships(ctx context.Context, db *sql.DB) ([]Relationship, error) {
	rows, err := db.QueryContext(ctx, introspectRelationshipsQuery)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []Relationship
	for rows.Next() {
		var r Relationship
		if err := rows.Scan(&r.Constraint, &r.ChildTable, &r.ChildCol, &r.ParentTable, &r.TenantCol); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// validate runs the two read-only counting queries for one relationship and
// collects capped id samples. The queries are built by the pure functions in
// this file (violationsQuery / crossTenantQuery) so they can be unit-tested
// without a database.
func validate(ctx context.Context, db *sql.DB, rel Relationship) (Finding, error) {
	f := Finding{Relationship: rel}

	vCount, vIDs, err := countAndSample(ctx, db, violationsQuery(rel), countSampleQuery(rel, false))
	if err != nil {
		return Finding{}, fmt.Errorf("violations: %w", err)
	}
	f.Violations, f.SampleViolationIDs = vCount, vIDs

	ctCount, ctIDs, err := countAndSample(ctx, db, crossTenantQuery(rel), countSampleQuery(rel, true))
	if err != nil {
		return Finding{}, fmt.Errorf("cross-tenant: %w", err)
	}
	f.CrossTenant, f.SampleCrossTenantIDs = ctCount, ctIDs
	return f, nil
}

func countAndSample(ctx context.Context, db *sql.DB, countQ, sampleQ string) (int, []string, error) {
	var n int
	if err := db.QueryRowContext(ctx, countQ).Scan(&n); err != nil {
		return 0, nil, err
	}
	if n == 0 {
		return 0, nil, nil
	}
	rows, err := db.QueryContext(ctx, sampleQ)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return 0, nil, err
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return n, ids, rows.Err()
}

func databaseLabel(ctx context.Context, db *sql.DB) string {
	var host, name string
	// inet_server_addr() is NULL over a unix socket; current_database() always works.
	if err := db.QueryRowContext(ctx,
		`SELECT COALESCE(host(inet_server_addr())||':'||inet_server_port()::text, 'local'), current_database()`).
		Scan(&host, &name); err != nil {
		return "unknown"
	}
	return host + "/" + name
}
