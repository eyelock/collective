#!/usr/bin/env bash
# Shared helpers for the sensor scripts. Sourced, never executed.
#
# Every sensor that sweeps the repository does the same two things: find the
# Go modules, then run a go command inside each one. Both have a wrinkle worth
# stating once rather than three times.

# go_modules <root> — print every Go module directory under <root>, one per
# line, relative to <root>.
#
# node_modules is excluded because pnpm vendors Go sources into some packages
# and they are not ours to analyse.
# Calibration fixtures are excluded. They contain modules built to BE broken —
# a `go vet` violation, an uncovered package — so a normal sweep would report
# them forever. They are still analysed, but only by `ynh check --calibrate`,
# which runs each sensor with the fixture as its working directory: the paths
# it sees are then relative to the fixture and do not carry this prefix, so the
# exclusion below does not fire and the fixture is observed exactly as intended.
FIXTURES_PREFIX="./tools/sensors/fixtures/"

go_modules() {
  local root="$1"
  (cd "$root" && find . -name go.mod -not -path "*/node_modules/*" 2>/dev/null) |
    while IFS= read -r mod; do
      case "$mod" in "$FIXTURES_PREFIX"*) continue;; esac
      dirname "$mod"
    done
}

# gowork_flag <root> <module-dir> — print "GOWORK=off" when <module-dir> is
# NOT a member of <root>/go.work, and nothing when it is.
#
# Why this exists: a go.mod that is deliberately outside the workspace still
# has to be analysed. `tools/demo-seed` is the case in this repository — it was
# removed from go.work on purpose (it has no intra-workspace imports, and
# being a member dragged rogpeppe/go-internal into the workspace build,
# requiring a newer toolchain than CI runs). Running `go vet ./...` inside it
# while a go.work exists at the root fails with
#
#   pattern ./...: directory prefix . does not contain modules listed in
#   go.work or their selected dependencies
#
# which is a TOOLING error, not a finding. GOWORK=off tells Go to ignore the
# workspace and resolve from the module's own go.mod. This is the same
# membership test tools/hooks/after-edit-sensor.sh already uses, and the same
# reason the Makefile's demo-seed targets set GOWORK=off.
#
# Note what this is NOT: excluding the module from the sweep. Silence would
# leave tools/demo-seed unanalysed forever while the sensor reported clean —
# exactly the failure `ynh check --calibrate` exists to catch.
gowork_flag() {
  local root="$1" mod="${2#./}"
  local abs d work rel
  abs=$(cd "$root/$mod" 2>/dev/null && pwd) || return 0

  # Go resolves a workspace by walking UP from the module, so this must too:
  # a calibration fixture carrying its own go.work has to be judged against
  # that one, not against the repository's.
  d="$abs"
  work=""
  while [ "$d" != "/" ] && [ -n "$d" ]; do
    if [ -f "$d/go.work" ]; then work="$d/go.work"; break; fi
    d=$(dirname "$d")
  done
  # No workspace anywhere above it — the module resolves on its own go.mod.
  [ -n "$work" ] || return 0

  rel="${abs#$(dirname "$work")/}"
  if grep -qE "^([[:space:]]+|use[[:space:]]+)\./${rel}[[:space:]]*$" "$work" 2>/dev/null; then
    return 0
  fi
  printf 'GOWORK=off'
}
