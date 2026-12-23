// Command rewrap-root-key rotates COLLECTIVE_ROOT_KEY by re-wrapping every
// workspace_keys row from an OLD root key to a NEW one (ADR-0101).
//
// COLLECTIVE_ROOT_KEY is the AES-256 root that wraps every per-workspace key
// (ADR-0062); those workspace keys in turn encrypt skill bodies (ADR-0062) and
// partner integration credentials (ADR-0086). It must NEVER be rotated by simply
// swapping the value — that orphans every wrapped key and permanently destroys
// everything encrypted at rest. Rotation is a re-WRAP: unwrap each workspace key
// with the old root, re-wrap it with the new root, write it back.
//
// This tool needs BOTH roots present:
//
//	COLLECTIVE_ROOT_KEY      the current/old root (decrypts what is there today)
//	COLLECTIVE_ROOT_KEY_NEW  the incoming root (encrypts going forward)
//
// Both are 64 hex chars (32 bytes). On AWS they are read from the env-file the
// boot shim materializes from SSM, which holds the new key alongside the old for
// the rotation window (ADR-0101).
//
// Safety model — fail-loud, never-partial:
//   - All rows are re-wrapped in ONE database transaction. A half-rotated table
//     is unreadable data, so ANY error rolls the whole transaction back and the
//     table is left exactly as it was.
//   - Each re-wrapped value is decrypt-verified under the new root BEFORE the
//     transaction commits (and the row's current value is verified decryptable by
//     the OLD root first — a row that the old root can't open aborts the run,
//     guarding against a wrong "old" key or a double application).
//   - --dry-run does the full re-wrap + verify of every row but rolls back, so it
//     proves the rotation will succeed without changing anything.
//
// Operational note: quiesce the writers (stop gateway + registry) for the
// rotation window so no new workspace_keys row is created with the old root
// between the re-wrap and the cutover. See docs/runbooks/lifecycle/secrets-setup.md.
//
// Exit status:
//
//	0  rotation committed (or --dry-run verified clean)
//	1  rotation aborted — the table was NOT modified (rolled back)
//	2  operational error (bad keys, could not connect)
//
// DATABASE_URL selects the target database (default: the local dev DSN).
package main

import (
	"context"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/jackc/pgx/v5"
)

const (
	// defaultDSN mirrors the migrate/fk-preflight tools and the services' default.
	defaultDSN = "postgres://collective:dev@localhost:5432/collective?sslmode=disable"

	envOldKey = "COLLECTIVE_ROOT_KEY"
	envNewKey = "COLLECTIVE_ROOT_KEY_NEW"
)

// exit codes — see the package doc.
const (
	exitOK      = 0
	exitAborted = 1
	exitOpError = 2
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	fs := flag.NewFlagSet("rewrap-root-key", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dryRun := fs.Bool("dry-run", false, "re-wrap + verify every row but ROLL BACK (changes nothing); proves the rotation will succeed")
	assumeYes := fs.Bool("yes", false, "required to actually commit the rotation (guards an irreversible bulk write)")
	fs.Usage = func() {
		fmt.Fprint(os.Stderr, `usage: rewrap-root-key [--dry-run | --yes]

Re-wrap every workspace_keys row from COLLECTIVE_ROOT_KEY (old) to
COLLECTIVE_ROOT_KEY_NEW (new), in one transaction, fail-loud-never-partial.

  --dry-run   verify the re-wrap of every row without committing
  --yes       commit the rotation (required for a real run)

env:
  COLLECTIVE_ROOT_KEY       current/old root (64 hex)   [required]
  COLLECTIVE_ROOT_KEY_NEW   incoming/new root (64 hex)  [required]
  DATABASE_URL              target database (default: local dev DSN)

exit: 0 committed/verified · 1 aborted (table untouched) · 2 operational error
`)
	}
	if err := fs.Parse(args); err != nil {
		return exitOpError
	}

	oldRoot, err := loadRootKey(envOldKey)
	if err != nil {
		fmt.Fprintln(os.Stderr, "rewrap-root-key: "+err.Error())
		return exitOpError
	}
	newRoot, err := loadRootKey(envNewKey)
	if err != nil {
		fmt.Fprintln(os.Stderr, "rewrap-root-key: "+err.Error())
		return exitOpError
	}
	if string(oldRoot) == string(newRoot) {
		fmt.Fprintf(os.Stderr, "rewrap-root-key: %s and %s are identical — nothing to rotate\n", envOldKey, envNewKey)
		return exitOpError
	}

	if !*dryRun && !*assumeYes {
		fmt.Fprintln(os.Stderr, "rewrap-root-key: refusing to commit without --yes (use --dry-run to rehearse). This bulk-rewrites every workspace key.")
		return exitOpError
	}

	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		dsn = defaultDSN
	}

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		fmt.Fprintln(os.Stderr, "rewrap-root-key: connect: "+err.Error())
		return exitOpError
	}
	defer func() { _ = conn.Close(ctx) }()

	rep, err := Rewrap(ctx, conn, oldRoot, newRoot, *dryRun)
	if err != nil {
		fmt.Fprintln(os.Stderr, "rewrap-root-key: ABORTED — "+err.Error())
		fmt.Fprintf(os.Stderr, "  the workspace_keys table was NOT modified (transaction rolled back).\n")
		return exitAborted
	}

	if rep.DryRun {
		_, _ = fmt.Fprintf(os.Stdout, "rewrap-root-key: DRY RUN OK — %d/%d workspace keys re-wrap + verify cleanly. Re-run with --yes to commit.\n", rep.Rewrapped, rep.Total)
	} else {
		_, _ = fmt.Fprintf(os.Stdout, "rewrap-root-key: DONE — %d workspace key(s) re-wrapped to the new root and committed.\n", rep.Rewrapped)
		_, _ = fmt.Fprintln(os.Stdout, "  Next: promote the new key to COLLECTIVE_ROOT_KEY, restart gateway + registry, verify, THEN retire the old SSM param/version.")
	}
	return exitOK
}

// loadRootKey decodes a 64-hex-char (32-byte) root key from the named env var.
func loadRootKey(envVar string) ([]byte, error) {
	raw := os.Getenv(envVar)
	if raw == "" {
		return nil, errors.New(envVar + " is not set (need both old and new roots; see --help)")
	}
	key, err := hex.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("%s is not valid hex: %w", envVar, err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("%s must be 32 bytes (64 hex chars), got %d", envVar, len(key))
	}
	return key, nil
}
