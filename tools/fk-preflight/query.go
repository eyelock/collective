package main

import (
	"fmt"
	"strings"
	"time"
)

// query.go — the PURE query builder. Given a Relationship (table/column names
// sourced from the live pg_catalog), it produces the read-only validation SQL.
// No database access here, so it is fully unit-tested.
//
// Every generated statement is a SELECT. The shapes:
//
//   violations:  child rows whose (collective_id, child_col) pair has NO parent
//                row in (collective_id, id) — orphan OR cross-tenant. A future
//                composite FK rejects all of these. NULL child_col rows are
//                excluded (MATCH SIMPLE skips them — they stay legal).
//
//   cross-tenant: the security-relevant subset — child_col DOES match a parent
//                id, but that parent's collective_id differs from the child's.
//                The single-column FK in force today allows this; the composite
//                FK forbids it. These are real cross-tenant references.
//
// Identifiers are catalog-sourced (relname/attname from pg_class/pg_attribute),
// so injection is not a live risk, but we double-quote them anyway per the
// house "be correct by construction" posture; quoteIdent rejects embedded
// quotes outright rather than escaping into a surprising identifier.

// quoteIdent double-quotes a SQL identifier. Catalog identifiers never contain a
// double-quote; if one somehow does, we panic rather than emit ambiguous SQL —
// this only runs on names introspected from our own schema.
func quoteIdent(id string) string {
	if strings.ContainsRune(id, '"') {
		panic("fk-preflight: refusing to quote identifier containing a double-quote: " + id)
	}
	return `"` + id + `"`
}

// childRef / parentRef / tenantRef are the qualified column expressions shared
// across the generated queries, computed once per Relationship.
func (r Relationship) childTbl() string  { return quoteIdent(r.ChildTable) }
func (r Relationship) parentTbl() string { return quoteIdent(r.ParentTable) }
func (r Relationship) childFK() string   { return "c." + quoteIdent(r.ChildCol) }
func (r Relationship) childCID() string  { return "c." + quoteIdent(r.TenantCol) }

// violationsQuery counts child rows that violate the future composite FK: a
// non-NULL child_col whose (collective_id, child_col) has no matching parent.
func violationsQuery(r Relationship) string {
	return "SELECT count(*) " + violationsBody(r)
}

// crossTenantQuery counts the cross-tenant subset: child_col matches some
// parent id, but that parent lives in a different collective.
func crossTenantQuery(r Relationship) string {
	return "SELECT count(*) " + crossTenantBody(r)
}

// countSampleQuery returns up to sampleCap child-row ids for the violations
// (crossTenant=false) or cross-tenant (crossTenant=true) set, ordered for
// determinism. The child PK is assumed to be "id" (every tenant-scoped table in
// this schema has one — the same assumption ADR-0067's parent UNIQUE relies on).
func countSampleQuery(r Relationship, crossTenant bool) string {
	body := violationsBody(r)
	if crossTenant {
		body = crossTenantBody(r)
	}
	return fmt.Sprintf("SELECT c.\"id\"::text %s ORDER BY c.\"id\" LIMIT %d", body, sampleCap)
}

// violationsBody is the FROM/WHERE shared by the violations count and sample.
// LEFT JOIN on (collective_id, child_col) -> (collective_id, id); a NULL parent
// id means no matching parent in the SAME collective. child_col IS NOT NULL
// preserves MATCH SIMPLE's "NULL FK is always legal" semantics.
func violationsBody(r Relationship) string {
	return fmt.Sprintf(
		"FROM %s c LEFT JOIN %s p ON p.%s = %s AND p.%s = %s WHERE %s IS NOT NULL AND p.%s IS NULL",
		r.childTbl(), r.parentTbl(),
		quoteIdent(r.TenantCol), r.childCID(),
		quoteIdent("id"), r.childFK(),
		r.childFK(),
		quoteIdent("id"),
	)
}

// crossTenantBody finds child rows whose child_col matches a parent id that
// EXISTS but in a DIFFERENT collective. We join parent on id alone, then keep
// rows where the collectives disagree. This is the breach the single-column FK
// permits and the composite FK forbids.
func crossTenantBody(r Relationship) string {
	return fmt.Sprintf(
		"FROM %s c JOIN %s p ON p.%s = %s WHERE %s IS NOT NULL AND p.%s <> %s",
		r.childTbl(), r.parentTbl(),
		quoteIdent("id"), r.childFK(),
		r.childFK(),
		quoteIdent(r.TenantCol), r.childCID(),
	)
}

func nowUTC() string { return time.Now().UTC().Format(time.RFC3339) }
