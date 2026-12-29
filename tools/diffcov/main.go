// diffcov — a diff-coverage gate for the Collective monorepo.
//
// Given a merged Go coverage profile and a git base ref, it computes what
// fraction of the *changed* Go statement-lines (this branch vs the base) are
// covered, and exits non-zero if that's below a threshold. This enforces
// "new/changed code must be tested" without a flat per-service floor — which
// would be wrong here, since meter/notifier are legitimately ~30% (irreducible
// DB/projection code, E2E-covered by the ADR-0030 seam strategy).
//
// Only lines that fall inside a coverage block (i.e. executable statements)
// count; comments, blank lines, decls, and imports are ignored — matching
// standard diff-coverage semantics.
//
// The parse + compute core is unit-tested (main_test.go); main() and the git
// invocation are kept thin (the only part that isn't unit-covered).
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// modulePrefix is stripped from coverage profile paths (which are import paths)
// to get repo-relative paths that match `git diff` output. Every module in the
// go.work shares this VCS prefix.
const modulePrefix = "github.com/eyelock/collective/"

// defaultExclude lists the file globs the gate does NOT measure (ADR-0036):
//   - *_store.go — the ADR-0030 data-access seam; pgx methods are SQL moved
//     verbatim from the handlers and are covered by E2E, not unit tests.
//   - main.go    — the composition root / wiring.
//   - clients/cli/cmd_interact.go, clients/cli/workspace_agents.go,
//     clients/cli/channels.go — CLI command implementations; thin HTTP wrappers
//     analogous to main.go wiring, E2E-covered.
//   - services/notifier/expiry.go, services/notifier/projection.go — event-
//     driven projection pipelines; no testable branch logic without a live DB.
//   - services/web/auth_oidc.go, services/web/session.go — OIDC/Keycloak
//     middleware; requires a live Keycloak instance to exercise any path.
//   - services/registry/handlers_core_agents.go — handlers that embed raw SQL
//     directly (ADR-0030 smell; extract to store once addressed); E2E-covered.
//   - services/gateway/registry_client.go — HTTP client wiring to the registry
//     service; analogous to a *_store.go but over HTTP instead of Postgres.
//   - tools/demo-seed/*.go — API-driven seed tool (ADR-0100); all logic is
//     live HTTP interaction, no unit-testable branches without mocking the
//     entire service layer; exercised end-to-end by make dev-seeded.
//
// A pattern containing "/" is matched against the full repo-relative path;
// otherwise against the file's basename. Excluding a file removes its changed
// lines from BOTH the numerator and denominator, so it neither helps nor hurts
// the percentage — it's simply out of scope for unit diff-coverage.
const defaultExclude = "*_store.go,main.go," +
	"clients/cli/cmd_interact.go,clients/cli/workspace_agents.go,clients/cli/channels.go," +
	// thin HTTP wrapper for member offboarding verbs; E2E-covered by tutorial ch62.
	"clients/cli/member.go," +
	"services/notifier/expiry.go,services/notifier/projection.go," +
	"services/web/auth_oidc.go,services/web/session.go," +
	"services/registry/handlers_core_agents.go," +
	"services/registry/handlers_onboarding.go," +
	// agent ownership-transfer HTTP handlers + CLI command (ADR-0109); the pure
	// gate logic lives in agent_nominations_logic.go and is unit-tested there.
	"services/registry/agent_nominations.go,clients/cli/agent_nominations.go," +
	"services/gateway/registry_client.go," +
	// Keycloak admin HTTP seams (ADR-0121) — the gateway's provisioner client and
	// the realm-reconcile migration. Like registry_client.go, these are external-
	// service HTTP wiring exercised by E2E (ch55) + the live realm-init proof; the
	// pure logic (splitName/sanitizeName) is unit-tested in keycloak_test.go.
	"services/gateway/keycloak.go,tools/provision-partner/realm_reconcile.go," +
	// calendar-adapter poll pipeline (ADR-0162 S4) — constructs ical/caldav
	// adapters from integration rows and drives the busy-interval replace loop;
	// event-driven wiring like notifier/projection.go, no unit-testable branch
	// logic without a live DB + calendar server. E2E-covered by ch68
	// (T68.31–36); the pure adapter/parse logic is unit-tested in adapters/.
	"services/gateway/schedule_calendar_adapters.go," +
	// provision-partner's data-access seam — store.go without the _store
	// suffix; pure SQL exercised by E2E + the tool's live verify-after.
	"tools/provision-partner/store.go," +
	// internal/platformmodeladmin, internal/consultancy, internal/transitions,
	// internal/review, and internal/forums data-access seams (ADR-0176 Tier 1
	// / ADR-0179 Tier 2 domain moves) — same store.go-without-the-_store-suffix
	// gap: PgxStore's SQL is E2E-covered, not unit-tested, per each package's
	// own Store interface doc comment.
	"services/gateway/internal/platformmodeladmin/store.go," +
	"services/gateway/internal/consultancy/store.go,services/gateway/internal/transitions/store.go," +
	// internal/integrations data-access seam (ADR-0179 Tier 2 slice 4) — same
	// store.go-without-the-_store-suffix gap: PgxStore's SQL is E2E-covered,
	// not unit-tested, per the package's own Store interface doc comment.
	"services/gateway/internal/integrations/store.go," +
	"services/gateway/internal/review/store.go,services/gateway/internal/tickets/store.go," +
	// internal/bindings data-access seam (ADR-0179 Tier 2 slice 10, the final
	// domain move) — same store.go-without-the-_store-suffix gap as above.
	"services/gateway/internal/bindings/store.go," +
	// internal/webhooks' dedup seam (ADR-0179 Tier 2 slice 2) — same gap:
	// PgxStore.ClaimDelivery's SQL (INSERT ... ON CONFLICT ... RETURNING) is
	// E2E-covered, not unit-tested; the interface doc comment says as much.
	"services/gateway/internal/webhooks/store.go," +
	"services/gateway/internal/forums/store.go," +
	// internal/schedule data-access seam (ADR-0162): PgxStore's SQL is
	// E2E-covered (ch67, ch68), not unit-tested, as its file header says.
	"services/gateway/internal/schedule/store.go," +
	// internal/identityproof data access: PgxStore's SQL and the statements that
	// run inside an integration change. The unit tests use a fake store; the
	// live-database tests in the gateway cover these two files.
	"services/gateway/internal/identityproof/store.go," +
	"services/gateway/internal/identityproof/end.go," +
	// demo-seed: API-driven integration tool (ADR-0100); no unit-testable logic.
	"tools/demo-seed/*.go"

// excluded reports whether repo-relative path p matches any exclude glob.
func excluded(p string, patterns []string) bool {
	base := path.Base(p)
	for _, pat := range patterns {
		if pat == "" {
			continue
		}
		target := base
		if strings.Contains(pat, "/") {
			target = p
		}
		if ok, _ := path.Match(pat, target); ok {
			return true
		}
	}
	return false
}

// block is a coverage block over [start,end] lines; covered when exec count>0.
type block struct {
	start, end int
	covered    bool
}

var profileLine = regexp.MustCompile(`^(.+):(\d+)\.\d+,(\d+)\.\d+ \d+ (\d+)$`)

// parseProfile maps repo-relative .go path → its coverage blocks.
func parseProfile(text string) map[string][]block {
	out := map[string][]block{}
	for _, ln := range strings.Split(text, "\n") {
		m := profileLine.FindStringSubmatch(strings.TrimSpace(ln))
		if m == nil {
			continue
		}
		path := strings.TrimPrefix(m[1], modulePrefix)
		start, _ := strconv.Atoi(m[2])
		end, _ := strconv.Atoi(m[3])
		count, _ := strconv.Atoi(m[4])
		out[path] = append(out[path], block{start: start, end: end, covered: count > 0})
	}
	return out
}

var diffHunk = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

// parseDiff maps repo-relative path → set of new-side line numbers added/changed,
// from `git diff --unified=0` output.
func parseDiff(text string) map[string]map[int]bool {
	out := map[string]map[int]bool{}
	var cur string
	for _, ln := range strings.Split(text, "\n") {
		if strings.HasPrefix(ln, "+++ ") {
			cur = strings.TrimPrefix(strings.TrimPrefix(ln, "+++ "), "b/")
			cur = strings.TrimSpace(cur)
			continue
		}
		if m := diffHunk.FindStringSubmatch(ln); m != nil && cur != "" {
			start, _ := strconv.Atoi(m[1])
			count := 1
			if m[2] != "" {
				count, _ = strconv.Atoi(m[2])
			}
			if out[cur] == nil {
				out[cur] = map[int]bool{}
			}
			for i := 0; i < count; i++ {
				out[cur][start+i] = true
			}
		}
	}
	return out
}

// coverResult is the diff-coverage outcome.
type coverResult struct {
	covered       int              // changed statement-lines that are covered
	coverable     int              // changed lines inside any coverage block
	uncovered     map[string][]int // path → uncovered coverable line numbers (for reporting)
	excludedFiles int              // changed files skipped by an exclude glob
}

func (r coverResult) pct() float64 {
	if r.coverable == 0 {
		return 100 // nothing coverable changed → vacuously passing
	}
	return float64(r.covered) / float64(r.coverable) * 100
}

// computeDiffCoverage intersects changed lines with coverage blocks. A changed
// line is "coverable" if inside any block, "covered" if inside any covered block.
// Files matching an exclude glob are skipped entirely (ADR-0036 seam layer).
func computeDiffCoverage(changed map[string]map[int]bool, blocks map[string][]block, exclude []string) coverResult {
	r := coverResult{uncovered: map[string][]int{}}
	for path, lines := range changed {
		if excluded(path, exclude) {
			r.excludedFiles++
			continue // E2E-owned seam / wiring — out of scope for unit diff-coverage
		}
		bs := blocks[path]
		if bs == nil {
			continue // file has no coverage data (e.g. not a tested Go pkg) → skip
		}
		for ln := range lines {
			inBlock, isCovered := false, false
			for _, b := range bs {
				if ln >= b.start && ln <= b.end {
					inBlock = true
					if b.covered {
						isCovered = true
						break
					}
				}
			}
			if !inBlock {
				continue
			}
			r.coverable++
			if isCovered {
				r.covered++
			} else {
				r.uncovered[path] = append(r.uncovered[path], ln)
			}
		}
	}
	return r
}

// ---- thin IO / wiring (not unit-covered) -----------------------------------

func gitDiff(base string, worktree bool) (string, error) {
	// CI gates committed PR state: three-dot, changes on HEAD vs the merge-base.
	// The local sensor (-worktree) gates what the agent has RIGHT NOW — committed
	// branch work plus uncommitted edits — so it gives feedback before a commit.
	rangeArg := base + "...HEAD"
	if worktree {
		rangeArg = base
	}
	// parseDiff needs the a/ b/ prefixes and plain text, whatever the user's git
	// config says: diff.mnemonicPrefix would otherwise match no file and pass.
	out, err := exec.Command("git", "diff", "--unified=0", "--no-color", "--no-ext-diff",
		"--src-prefix=a/", "--dst-prefix=b/", rangeArg, "--", "*.go").Output()
	return string(out), err
}

// run is the testable core of the command: it computes diff coverage from the
// profile + diff text, writes the report, and reports whether the gate passed.
func run(out io.Writer, profileText, diffText, base string, threshold float64, exclude []string) bool {
	res := computeDiffCoverage(parseDiff(diffText), parseProfile(profileText), exclude)
	report(out, res, base, threshold)
	return res.pct() >= threshold
}

func main() {
	profilePath := flag.String("profile", "", "merged Go coverage profile")
	base := flag.String("base", "origin/develop", "base ref to diff against")
	threshold := flag.Float64("threshold", 60, "minimum % of changed statement-lines covered")
	excludeCSV := flag.String("exclude", defaultExclude, "comma-separated file globs to skip (ADR-0036 seam layer); basename match unless the pattern contains '/'")
	worktree := flag.Bool("worktree", false, "diff the working tree (committed + uncommitted) vs base, instead of base...HEAD — for the local sensor")
	flag.Parse()

	var exclude []string
	for _, p := range strings.Split(*excludeCSV, ",") {
		if p = strings.TrimSpace(p); p != "" {
			exclude = append(exclude, p)
		}
	}

	if *profilePath == "" {
		fmt.Fprintln(os.Stderr, "diffcov: -profile is required")
		os.Exit(2)
	}
	prof, err := os.ReadFile(*profilePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "diffcov: read profile: %v\n", err)
		os.Exit(2)
	}
	diff, err := gitDiff(*base, *worktree)
	if err != nil {
		fmt.Fprintf(os.Stderr, "diffcov: git diff: %v\n", err)
		os.Exit(2)
	}
	if !run(os.Stdout, string(prof), diff, *base, *threshold, exclude) {
		os.Exit(1)
	}
}

func report(w io.Writer, r coverResult, base string, threshold float64) {
	_, _ = fmt.Fprintf(w, "diff coverage vs %s: %.1f%% of %d changed statement-lines covered (threshold %.0f%%)\n",
		base, r.pct(), r.coverable, threshold)
	if r.excludedFiles > 0 {
		_, _ = fmt.Fprintf(w, "  (%d changed file(s) excluded as E2E-owned seam/wiring — ADR-0036)\n", r.excludedFiles)
	}
	if r.pct() >= threshold {
		_, _ = fmt.Fprintln(w, "✓ diff-coverage gate passed")
		return
	}
	_, _ = fmt.Fprintln(w, "✗ diff-coverage gate FAILED — uncovered changed lines:")
	paths := make([]string, 0, len(r.uncovered))
	for p := range r.uncovered {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		lines := r.uncovered[p]
		sort.Ints(lines)
		_, _ = fmt.Fprintf(w, "  %s: %v\n", p, lines)
	}
}
