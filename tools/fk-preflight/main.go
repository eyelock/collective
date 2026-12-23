// Command fk-preflight is the READ-ONLY pre-apply gate for ADR-0067
// (composite (collective_id, id) foreign keys for tenant integrity).
//
// ADR-0067 rewrites every FK between two tenant-scoped tables from
// `FOREIGN KEY (parent_col) REFERENCES parent(id)` to
// `FOREIGN KEY (collective_id, parent_col) REFERENCES parent(collective_id, id)`,
// so a child can never reference a parent in a different collective. The
// constraint add validates immediately, so a pre-existing cross-tenant row
// makes the migration fail and roll back. This tool answers the question the
// migration would otherwise answer destructively: *does any live data already
// violate the future constraint?* — without touching the schema.
//
// It introspects the live schema for the composite FKs in scope (drift-proof:
// it reads what is actually there, not a static list — see preflight.go), then
// for each relationship runs a LEFT JOIN that finds child rows whose
// (collective_id, parent_col) pair has no matching parent. Cross-tenant
// anomalies (a child whose parent_col matches a parent id that lives in a
// *different* collective) are the security-relevant finds and are counted
// separately.
//
// Output: a human-readable report on stdout plus a machine-readable JSON file
// (default fk-preflight-report.json, or --json <path>). Exit status:
//
//	0  no cross-tenant anomalies (clean, or only NULL/orphan noise) — the gate is green
//	1  at least one cross-tenant anomaly found — DO NOT apply ADR-0067 until fixed
//	2  operational error (could not connect, introspect, or query)
//
// STRICTLY READ-ONLY. Every statement issued is a SELECT. No DDL, no DML, no
// explicit locks, no advisory locks. It runs in the default READ COMMITTED
// isolation level and takes only the ordinary ACCESS SHARE locks that any
// SELECT takes (released at statement/transaction end). It is safe to run
// against a live database under load, including production. See preflight.go
// for the per-statement read-only posture.
//
// DATABASE_URL selects the target database (default: the local dev DSN, the
// same default the migrate tool and services use).
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"os"

	// pgx's database/sql driver — registers the "pgx" driver name, matching the
	// migrate tool. We only ever issue SELECTs through this handle.
	_ "github.com/jackc/pgx/v5/stdlib"
)

const (
	// defaultDSN mirrors the migrate tool and the services' default.
	defaultDSN = "postgres://collective:dev@localhost:5432/collective?sslmode=disable"
	// defaultJSONPath is where the machine-readable report lands when --json is
	// not given. It sits alongside wherever the tool is invoked.
	defaultJSONPath = "fk-preflight-report.json"
	// sampleCap bounds how many violating ids we collect per relationship, so a
	// large drift can't blow up memory or the report. The ADR brief fixes 5.
	sampleCap = 5
)

// exit codes — see the package doc.
const (
	exitClean       = 0
	exitCrossTenant = 1
	exitOpError     = 2
)

func main() {
	os.Exit(run(os.Args[1:]))
}

// run wires flags, opens the (read-only) DB handle, runs the preflight, and
// returns the process exit code. Writes go to os.Stdout/os.Stderr directly —
// matching the migrate tool — so terminal-write errors are intentionally
// unchecked (there is nothing to do if writing the report fails).
func run(args []string) int {
	fs := flag.NewFlagSet("fk-preflight", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	jsonPath := fs.String("json", defaultJSONPath, "path for the machine-readable JSON report")
	noJSON := fs.Bool("no-json", false, "skip writing the JSON report (stdout report only)")
	fs.Usage = func() {
		fmt.Fprint(os.Stderr, `usage: fk-preflight [flags]

Read-only pre-apply gate for ADR-0067 composite (collective_id, id) FKs.
Introspects the live schema, then checks every composite FK for child rows
that would violate the constraint, flagging cross-tenant anomalies loudly.

flags:
  --json <path>   write the machine-readable report here (default fk-preflight-report.json)
  --no-json       do not write a JSON report

exit: 0 clean · 1 cross-tenant anomaly found · 2 operational error
DATABASE_URL selects the target database (default: local dev DSN).
`)
	}
	if err := fs.Parse(args); err != nil {
		return exitOpError
	}

	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		dsn = defaultDSN
	}

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fk-preflight: open db: "+err.Error())
		return exitOpError
	}
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	report, err := Preflight(ctx, db)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fk-preflight: "+err.Error())
		return exitOpError
	}

	// Stdout write errors are unactionable (the report is the whole output); the
	// gate's signal of record is the exit code, so we ignore the write result.
	_, _ = fmt.Fprint(os.Stdout, RenderText(report))

	if !*noJSON {
		if err := WriteJSON(*jsonPath, report); err != nil {
			fmt.Fprintln(os.Stderr, "fk-preflight: write json: "+err.Error())
			return exitOpError
		}
		_, _ = fmt.Fprintf(os.Stdout, "\nMachine-readable report written to %s\n", *jsonPath)
	}

	if report.CrossTenantTotal > 0 {
		fmt.Fprintf(os.Stderr, "fk-preflight: FAIL — %d cross-tenant anomalies across %d relationships; ADR-0067 MUST NOT be applied until these are resolved\n",
			report.CrossTenantTotal, report.RelationshipsWithCrossTenant())
		return exitCrossTenant
	}
	return exitClean
}
