#!/usr/bin/env bash
# collective-css-regrow-check — stop collective.css creeping back up (#429).
#
# The Basecoat migration (ADR-0124) exists to keep collective.css to the
# Collective-specific layout/semantics Basecoat has no opinion on — everything
# else should be a literal Basecoat class, not a hand-rolled duplicate. Without
# a gate, that discipline erodes one feature PR at a time: a new component
# ships its own CSS instead of reaching for an existing pattern, and the file
# creeps back toward the 2,509-line/403-selector state #429 was filed against.
#
# This counts selectors (a `^\.` rule start — the same metric #429 itself uses)
# against a committed ceiling in tools/collective-css-selector-baseline.txt.
# Selector count, not line count, is the gate: this file's comments are
# extensive and genuinely useful (every non-obvious rule explains its own WHY),
# so penalizing line growth would create friction against good documentation.
#
# A real, deliberate CSS addition is expected to happen sometimes (a new
# component genuinely has no Basecoat equivalent — see collective-ux's
# "Components Basecoat doesn't ship" section). When that's the case, bump the
# baseline file in the SAME PR, so the reviewer sees the number move and can
# ask whether the addition earns its keep, rather than the file silently
# growing with no signal at all.
#
# Run via: make check-collective-css-regrow (wired into CI, part of All Clear).
set -uo pipefail
# ROOT is the WORKING DIRECTORY, not the location of this script. `ynh check`
# runs a sensor from the tree under test, and `ynh check --calibrate` runs it
# from a reference fixture; a script that resolved its root from $0 would
# analyse this repository in both cases, so the fixture would prove nothing and
# --cwd would be silently ignored. Under `make`, $PWD is the repo root anyway.
REPO_ROOT="$PWD"
cd "$REPO_ROOT"

CSS_FILE="services/web/static/collective.css"
BASELINE_FILE="tools/collective-css-selector-baseline.txt"

if [ ! -f "$CSS_FILE" ]; then
  echo "collective-css-regrow-check: $CSS_FILE not found" >&2
  exit 1
fi
if [ ! -f "$BASELINE_FILE" ]; then
  echo "collective-css-regrow-check: $BASELINE_FILE not found — run 'make check-collective-css-regrow' once to see the current count, then create it." >&2
  exit 1
fi

current=$(grep -c "^\." "$CSS_FILE")
baseline=$(tr -d '[:space:]' < "$BASELINE_FILE")
lines=$(wc -l < "$CSS_FILE" | tr -d '[:space:]')

if ! [[ "$baseline" =~ ^[0-9]+$ ]]; then
  echo "collective-css-regrow-check: $BASELINE_FILE does not contain a plain integer (got \"$baseline\")" >&2
  exit 1
fi

if [ "$current" -gt "$baseline" ]; then
  echo "collective-css-regrow-check FAILED — collective.css grew from $baseline to $current top-level selectors."
  echo "If this growth is deliberate (a genuinely new, Basecoat-has-no-equivalent"
  echo "component — see collective-ux's \"Components Basecoat doesn't ship\" section"
  echo "before assuming that), update $BASELINE_FILE to $current in this PR so the"
  echo "reviewer sees the number move. If it's accidental duplication, reach for the"
  echo "existing Basecoat class or col-* pattern instead — see .agents/skills/collective-ux/SKILL.md."
  exit 1
fi

echo "collective-css-regrow-check OK — $current selectors (baseline $baseline, $lines lines)."
