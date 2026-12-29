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
# Exit 0 = gate passed (or nothing to measure). Exit 1 = gate FAILED.
# Exit 0 is also returned when the base ref can't be resolved (e.g. a detached
# checkout with no develop) — a sensor must never wedge the turn on plumbing.
#
# Every `exit 0` below is one of those deliberate "nothing to compare"
# early-outs, and each says which. The gate verdict itself comes from the
# final `go run ./tools/diffcov` (exit 1 when coverage of the changed lines
# is under THRESHOLD, 2 on a plumbing error) and is propagated explicitly at
# the bottom of this file rather than left to fall out of the last command.
set -uo pipefail

# mapfile and declare -A need bash 4; macOS ships 3.2 at /bin/bash. Say "cannot
# run" (exit 2) rather than let a missing builtin read as a gate failure.
if [ "${BASH_VERSINFO[0]:-0}" -lt 4 ]; then
  echo "diff-coverage: needs bash 4 or newer (this is ${BASH_VERSION:-unknown}); cannot run" >&2
  exit 2
fi
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# ROOT is the WORKING DIRECTORY, not this script's repository — see lint.sh for
# the full reasoning. This sensor previously cd'd to its own root, which made it
# measure this repository whatever tree it was pointed at, so its reference
# fixture could never have failed and --cwd was ignored.
ROOT=$PWD
# shellcheck source=tools/sensors/lib.sh
. "$HERE/lib.sh"
cd "$ROOT"

THRESHOLD="${DIFFCOV_THRESHOLD:-60}"
EXCLUDE="${DIFFCOV_EXCLUDE:-*_store.go,main.go,services/registry/server.go,clients/cli/cmd_interact.go,clients/cli/workspace_agents.go,clients/cli/channels.go,clients/cli/member.go,services/notifier/expiry.go,services/notifier/projection.go,services/web/auth_oidc.go,services/web/session.go,services/registry/handlers_core_agents.go,services/registry/handlers_onboarding.go,services/registry/agent_nominations.go,clients/cli/agent_nominations.go,services/gateway/registry_client.go,services/gateway/keycloak.go,services/gateway/inbound_resolver.go,services/gateway/schedule_calendar_adapters.go,tools/provision-partner/store.go,tools/provision-partner/seed_fixtures.go,tools/provision-partner/collective_workspace.go,tools/provision-partner/realm_reconcile.go,tools/demo-seed/*.go,services/gateway/internal/outbox/outbox.go,services/gateway/internal/pending/pending.go,services/gateway/internal/workspacekey/workspacekey.go,services/gateway/internal/partyclient/partyclient.go,services/gateway/internal/platformmodeladmin/store.go,services/gateway/internal/consultancy/store.go,services/gateway/internal/transitions/store.go,services/gateway/internal/integrations/store.go,services/gateway/internal/review/store.go,services/gateway/internal/tickets/store.go,services/gateway/internal/bindings/store.go,services/gateway/internal/webhooks/store.go,services/gateway/internal/forums/store.go,services/gateway/internal/schedule/store.go,services/gateway/internal/identityproof/store.go,services/gateway/internal/identityproof/end.go}"

# Resolve the base ref: prefer origin/develop, fall back to local develop.
BASE=""
for ref in origin/develop develop; do
  if git rev-parse --verify --quiet "$ref" >/dev/null; then BASE="$ref"; break; fi
done
if [ -z "$BASE" ]; then
  echo "diff-coverage: no develop base ref — skipping (nothing to compare against)"
  exit 0
fi

MERGE_BASE=$(git merge-base HEAD "$BASE" 2>/dev/null || true)
if [ -z "$MERGE_BASE" ]; then
  echo "diff-coverage: no merge-base with $BASE — skipping"
  exit 0
fi

# Which Go modules did this branch touch? Worktree vs merge-base — includes
# uncommitted edits, matching the -worktree mode we hand diffcov below.
mapfile -t CHANGED_GO < <(git diff --name-only "$MERGE_BASE" -- '*.go' 2>/dev/null)
if [ "${#CHANGED_GO[@]}" -eq 0 ]; then
  echo "diff-coverage vs $BASE: no changed .go files — pass"
  exit 0
fi

# Walk each changed file up to its nearest go.mod to find the module root.
declare -A MODS=()
for f in "${CHANGED_GO[@]}"; do
  d=$(dirname "$f")
  while [ "$d" != "." ] && [ "$d" != "/" ]; do
    if [ -f "$d/go.mod" ]; then MODS["$d"]=1; break; fi
    d=$(dirname "$d")
  done
  [ -f "go.mod" ] && [ "$d" = "." ] && MODS["."]=1
done
if [ "${#MODS[@]}" -eq 0 ]; then
  echo "diff-coverage vs $BASE: changed .go files map to no Go module — skipping"
  exit 0
fi

PROFILE_DIR=$(mktemp -d)
trap 'rm -rf "$PROFILE_DIR"' EXIT
MERGED="$PROFILE_DIR/merged.cov"
echo "mode: set" > "$MERGED"

for mod in "${!MODS[@]}"; do
  name=$(echo "$mod" | tr '/.' '__')
  prof="$PROFILE_DIR/${name}.out"
  (cd "$mod" && env $(gowork_flag "$ROOT" "$mod") go test -coverprofile="$prof" ./... >/dev/null 2>&1) || true
  [ -f "$prof" ] && grep -h -v '^mode:' "$prof" >> "$MERGED" 2>/dev/null || true
done

go run ./tools/diffcov -profile "$MERGED" -base "$MERGE_BASE" -threshold "$THRESHOLD" -exclude "$EXCLUDE" -worktree
rc=$?

# Explicit, so that appending anything below this line cannot silently turn a
# failing gate green — the defect this whole pass exists to remove.
exit "$rc"
