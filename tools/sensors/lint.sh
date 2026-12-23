#!/usr/bin/env bash
# lint sensor — runs golangci-lint across every Go module, surfaces findings.
# Concise plain-text output so a loop driver can include it in the
# next turn without overwhelming context.
#
# This runs golangci-lint, not `go vet`, because .golangci.yml is the
# project's actual linting standard and `make lint` / CI gate on it. The
# sensor previously ran `go vet` while being named for the linter it did not
# run — a far narrower check than the one anyone reading `lint` would assume.
# golangci-lint's `standard` set includes govet, so nothing is lost.
#
# Exit 0 = clean across every module. Exit 1 = findings. Exit 2 = the linter
# is not installed, which is a plumbing failure and must not be mistaken for
# a clean result.
#
# ROOT is the WORKING DIRECTORY, not the location of this script. `ynh check`
# runs a sensor from the tree under test, and `ynh check --calibrate` runs it
# from a reference fixture; a sensor that cd'd to its own repository root would
# analyse the repository in both cases and the fixture would prove nothing.
# SELF stays pinned to this checkout for things that belong to the sensor
# rather than to the tree it is examining.
set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
SELF=$(cd "$HERE/../.." && pwd)
ROOT=$PWD
# shellcheck source=tools/sensors/lib.sh
. "$HERE/lib.sh"

if ! command -v golangci-lint >/dev/null 2>&1; then
  echo "lint: golangci-lint not found — see https://golangci-lint.run/welcome/install/ (v2.x)" >&2
  exit 2
fi

# golangci-lint shares ONE cache across all git worktrees by default
# (~/Library/Caches/golangci-lint, keyed by absolute file path), so parallel
# worktrees poison each other: once a worktree is removed post-merge its stale
# entries bleed into surviving trees as "no such file or directory" warnings
# followed by a phantom errcheck failure. Scope the cache to THIS checkout, as
# the Makefile's lint target does, giving each worktree a cache that dies with
# it. A cache the caller chose is kept only inside a ynf container (it has
# /run/ynf, where the cache is the container's own); anywhere else a
# GOLANGCI_LINT_CACHE from a shell profile would bring the shared cache back, so
# it is ignored, as make lint ignores it.
if [ -d /run/ynf ]; then
  export GOLANGCI_LINT_CACHE="${GOLANGCI_LINT_CACHE:-$SELF/.golangci-cache}"
else
  export GOLANGCI_LINT_CACHE="$SELF/.golangci-cache"
fi

found=0
cleaned=0
while IFS= read -r dir; do
  # Modules outside go.work need GOWORK=off, or golangci-lint reports a
  # workspace resolution error instead of analysing them. See lib.sh.
  flag=$(gowork_flag "$ROOT" "$dir")
  out=$( (cd "$dir" && env $flag golangci-lint run ./... 2>&1) ); rc=$?

  # Same stale-cache recovery the Makefile carries: clear once, retry once.
  if [ "$rc" -ne 0 ] && [ "$cleaned" = "0" ] && printf '%s' "$out" | grep -q 'no such file or directory'; then
    golangci-lint cache clean >/dev/null 2>&1
    cleaned=1
    out=$( (cd "$dir" && env $flag golangci-lint run ./... 2>&1) ); rc=$?
  fi

  # Key off the exit code, NOT off whether anything was printed: golangci-lint
  # writes "0 issues." on a clean module, so testing for non-empty output
  # would report every module as a finding and the sensor could never come
  # back clean.
  if [ "$rc" -ne 0 ]; then
    echo "=== $dir ==="
    echo "$out"
    found=1
  fi
done < <(go_modules "$ROOT")

if [ "$found" = "0" ]; then
  echo "golangci-lint: clean across all modules."
fi

# The script's own exit is what a gate reads — derive it from what was
# actually observed rather than falling off the end with status 0.
exit "$found"
