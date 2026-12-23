package main

// erd_store.go — the Postgres introspection feeding the ERD renderer. This is
// the SQL seam (information_schema / pg_catalog reads); like every *_store.go it
// is E2E-covered, not unit-tested (ADR-0030/0036). The pure rendering it feeds
// lives in erd.go.

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"sort"
)

// generateERD introspects the live schema and writes the Mermaid diagram.
func generateERD(ctx context.Context, db *sql.DB, w io.Writer) error {
	cols, tables, err := erdColumns(ctx, db)
	if err != nil {
		return fmt.Errorf("introspect columns: %w", err)
	}
	fks, err := erdForeignKeys(ctx, db)
	if err != nil {
		return fmt.Errorf("introspect foreign keys: %w", err)
	}
	return renderERD(w, cols, tables, fks)
}

// erdColumns returns columns grouped by table (ordinal order) plus the sorted
// table list, with per-column PK/FK/UK participation. goose_db_version is excluded.
func erdColumns(ctx context.Context, db *sql.DB) (map[string][]erdColumn, []string, error) {
	const q = `
SELECT c.table_name, c.column_name, c.data_type, c.udt_name, c.is_nullable,
       COALESCE(bool_or(tc.constraint_type = 'PRIMARY KEY'), false) AS is_pk,
       COALESCE(bool_or(tc.constraint_type = 'FOREIGN KEY'), false) AS is_fk,
       COALESCE(bool_or(tc.constraint_type = 'UNIQUE'),      false) AS is_uk
FROM information_schema.columns c
LEFT JOIN information_schema.key_column_usage kcu
  ON kcu.table_schema = c.table_schema AND kcu.table_name = c.table_name AND kcu.column_name = c.column_name
LEFT JOIN information_schema.table_constraints tc
  ON tc.constraint_name = kcu.constraint_name AND tc.table_schema = kcu.table_schema
WHERE c.table_schema = 'public' AND c.table_name <> 'goose_db_version'
GROUP BY c.table_name, c.column_name, c.data_type, c.udt_name, c.is_nullable, c.ordinal_position
ORDER BY c.table_name, c.ordinal_position`
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()

	out := map[string][]erdColumn{}
	for rows.Next() {
		var t, nullable string
		var c erdColumn
		if err := rows.Scan(&t, &c.name, &c.dataType, &c.udt, &nullable, &c.isPK, &c.isFK, &c.isUK); err != nil {
			return nil, nil, err
		}
		c.nullable = nullable == "YES"
		out[t] = append(out[t], c)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	tables := make([]string, 0, len(out))
	for t := range out {
		tables = append(tables, t)
	}
	sort.Strings(tables)
	return out, tables, nil
}

// erdForeignKeys reads FKs from pg_catalog (conkey arrays) to get the child
// columns per constraint without the information_schema composite cross-product.
func erdForeignKeys(ctx context.Context, db *sql.DB) ([]erdFK, error) {
	const q = `
SELECT cl.relname AS child, ref.relname AS parent,
       (SELECT string_agg(att.attname, ',' ORDER BY ord)
        FROM unnest(con.conkey) WITH ORDINALITY AS k(attnum, ord)
        JOIN pg_attribute att ON att.attrelid = con.conrelid AND att.attnum = k.attnum) AS child_cols
FROM pg_constraint con
JOIN pg_class cl       ON cl.oid = con.conrelid
JOIN pg_class ref      ON ref.oid = con.confrelid
JOIN pg_namespace n    ON n.oid = cl.relnamespace
WHERE con.contype = 'f' AND n.nspname = 'public'
ORDER BY child, parent, child_cols`
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []erdFK
	for rows.Next() {
		var fk erdFK
		if err := rows.Scan(&fk.child, &fk.parent, &fk.cols); err != nil {
			return nil, err
		}
		out = append(out, fk)
	}
	return out, rows.Err()
}
