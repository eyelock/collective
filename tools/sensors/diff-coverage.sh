#!/usr/bin/env bash
# diff-coverage sensor — the local mirror of CI's diff-coverage gate (#58).
#
# Fails when <THRESHOLD% of the Go statement-lines this branch changed (vs the
# base branch) are covered by unit tests. The ADR-0030 E2E-owned seam/wiring
# (*_store.go, main.go, services/registry/server.go — the registry's own
# newServer DI wiring, same class as main.go) is excluded — see ADR-0036 and
# tools/diffcov.
#
# Kept fast enough to run at turn-end (on_stop) and pre-commit by generating
# coverage ONLY for the Go modules this branch touched. Every changed .go file
# lives in a touched module, so nothing the gate measures is missed.
#
# Exit 0 = the gate passed, or no .go file changed.
# Exit 1 = gate FAILED: under the threshold.
# Exit 2 = CANNOT RUN: nothing was measured, or the figure cannot be trusted
#          (no bash 4, no develop ref or merge base, untracked .go files, a
#          module whose tests fail or do not build). Never a pass.
#
# Unit tests only, no database: DATABASE_URL and DEMO_SEED_DSN are unset. The
# threshold and the exclude list cannot be overridden from the environment.
set -uo pipefail

cannot() {
  echo "diff-coverage: CANNOT RUN, so not a pass: $*" >&2
  exit 2
}

# mapfile and declare -A need bash 4; macOS ships 3.2 at /bin/bash, so look for
# a newer one before giving up.
if [ "${BASH_VERSINFO[0]:-0}" -lt 4 ]; then
  # shellcheck disable=SC2016 # expands in the candidate shell
  for b in "$(command -v bash)" /opt/homebrew/bin/bash /usr/local/bin/bash; do
    if [ -x "$b" ] && "$b" -c '[ "${BASH_VERSINFO[0]}" -ge 4 ]' 2>/dev/null; then
      exec "$b" "${BASH_SOURCE[0]}" "$@"
    fi
  done
  cannot "needs bash 4 or newer (this is ${BASH_VERSION:-unknown}); install one with Homebrew"
fi
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# ROOT is the repository of the WORKING DIRECTORY, not this script's — see
# lint.sh for the full reasoning. This sensor previously cd'd to its own root,
# which made it measure this repository whatever tree it was pointed at, so
# --cwd was ignored.
ROOT=$(git rev-parse --show-toplevel 2>/dev/null) || cannot "$PWD is not in a git worktree"
# shellcheck source=tools/sensors/lib.sh
. "$HERE/lib.sh"
cd "$ROOT" || cannot "cannot enter $ROOT"
command -v go >/dev/null 2>&1 || cannot "go is not on PATH"
unset DATABASE_URL DEMO_SEED_DSN

THRESHOLD=60
EXCLUDE="*_store.go,main.go,services/registry/server.go,clients/cli/cmd_interact.go,clients/cli/workspace_agents.go,clients/cli/channels.go,clients/cli/member.go,services/notifier/expiry.go,services/notifier/projection.go,services/web/auth_oidc.go,services/web/session.go,services/registry/handlers_core_agents.go,services/registry/handlers_onboarding.go,services/registry/agent_nominations.go,clients/cli/agent_nominations.go,services/gateway/registry_client.go,services/gateway/keycloak.go,services/gateway/inbound_resolver.go,services/gateway/schedule_calendar_adapters.go,tools/provision-partner/store.go,tools/provision-partner/seed_fixtures.go,tools/provision-partner/collective_workspace.go,tools/provision-partner/realm_reconcile.go,tools/demo-seed/*.go,services/gateway/internal/outbox/outbox.go,services/gateway/internal/pending/pending.go,services/gateway/internal/workspacekey/workspacekey.go,services/gateway/internal/partyclient/partyclient.go,services/gateway/internal/platformmodeladmin/store.go,services/gateway/internal/consultancy/store.go,services/gateway/internal/transitions/store.go,services/gateway/internal/integrations/store.go,services/gateway/internal/review/store.go,services/gateway/internal/tickets/store.go,services/gateway/internal/bindings/store.go,services/gateway/internal/webhooks/store.go,services/gateway/internal/forums/store.go,services/gateway/internal/schedule/store.go,services/gateway/internal/identityproof/store.go,services/gateway/internal/identityproof/end.go"

# Resolve the base ref: prefer origin/develop, fall back to local develop.
BASE=""
for ref in origin/develop develop; do
  if git rev-parse --verify --quiet "$ref" >/dev/null; then BASE="$ref"; break; fi
done
[ -n "$BASE" ] || cannot "no origin/develop or develop ref (git fetch origin develop)"

MERGE_BASE=$(git merge-base HEAD "$BASE" 2>/dev/null) || cannot "no merge base with $BASE"

# Calibration fixtures are deliberately broken modules (see lib.sh).
GO_FILES=('*.go' ':(exclude)tools/sensors/fixtures')

UNTRACKED=$(git ls-files --others --exclude-standard -- "${GO_FILES[@]}") || cannot "git ls-files failed"
[ -z "$UNTRACKED" ] || cannot "untracked .go files are not measured; git add them first:
$UNTRACKED"

# Which Go modules did this branch touch? Worktree vs merge-base — includes
# uncommitted edits, matching the -worktree mode we hand diffcov below.
CHANGED=$(git -c core.quotePath=false diff --name-only "$MERGE_BASE" -- "${GO_FILES[@]}") ||
  cannot "git diff against $MERGE_BASE failed"
if [ -z "$CHANGED" ]; then
  echo "diff-coverage vs $BASE: no changed .go files — pass"
  exit 0
fi
mapfile -t CHANGED_GO <<<"$CHANGED"

# Walk each changed file up to its nearest go.mod to find the module root.
declare -A MODS=()
for f in "${CHANGED_GO[@]}"; do
  d=$(dirname "$f")
  while [ "$d" != "." ] && [ ! -f "$d/go.mod" ]; do d=$(dirname "$d"); done
  if [ -f "$d/go.mod" ]; then
    MODS["$d"]=1
  elif [ -f "$f" ]; then
    cannot "$f is in no Go module, so it cannot be measured"
  fi
done
if [ "${#MODS[@]}" -eq 0 ]; then
  echo "diff-coverage vs $BASE: no changed .go files left to measure (deletions only) — pass"
  exit 0
fi

PROFILE_DIR=$(mktemp -d) || cannot "mktemp failed"
trap 'rm -rf "$PROFILE_DIR"' EXIT
MERGED="$PROFILE_DIR/merged.cov"
echo "mode: set" > "$MERGED"

# A module that fails or does not build drops out of the profile, and lines
# with no profile data are not counted: that would read as a pass.
FAILED=()
for mod in "${!MODS[@]}"; do
  name=$(echo "$mod" | tr '/.' '__')
  prof="$PROFILE_DIR/${name}.out"
  log="$PROFILE_DIR/${name}.log"
  # shellcheck disable=SC2046 # gowork_flag prints one assignment or nothing
  if (cd "$mod" && env $(gowork_flag "$ROOT" "$mod") go test -coverprofile="$prof" ./... >"$log" 2>&1) &&
    [ -f "$prof" ]; then
    grep -h -v '^mode:' "$prof" >>"$MERGED"
  else
    FAILED+=("$mod")
    echo "== go test failed in $mod" >&2
    tail -n 30 "$log" >&2
  fi
done
[ "${#FAILED[@]}" -eq 0 ] || cannot "go test failed or did not build in: ${FAILED[*]}"

# go run turns every non-zero exit into 1, so read the verdict, not the status.
out=$(go run ./tools/diffcov -profile "$MERGED" -base "$MERGE_BASE" -threshold "$THRESHOLD" -exclude "$EXCLUDE" -worktree 2>&1)
rc=$?
printf '%s\n' "$out"
case "$rc:$out" in
  0:*"diff-coverage gate passed"*) rc=0 ;;
  1:*"diff-coverage gate FAILED"*) rc=1 ;;
  *) cannot "diffcov gave no verdict (exit $rc)" ;;
esac

# Explicit, so that appending anything below this line cannot silently turn a
# failing gate green — the defect this whole pass exists to remove.
exit "$rc"
