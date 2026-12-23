#!/usr/bin/env bash
# suppressions sensor — counts directives that silence a linter or type
# checker, so that silencing a finding is itself a finding.
#
# Why this is a SEPARATE sensor rather than `ratchet: count` on `lint`.
# The gaming vector for any ratchet is suppression, not relocation. But a
# `//nolint` does not add a line to golangci-lint's output — it REMOVES one.
# Counting the lint sensor's findings therefore goes DOWN when an agent
# silences something, which is the wrong direction. Only a sensor that counts
# the directives themselves can see it.
#
# Declared `ratchet: count` in .agents/harness/plugin.json: fingerprints normalise
# line numbers and deduplicate, so a second identical `//nolint` in a file that
# already has one changes neither the fingerprint set nor the distinct-line
# count. The total is the finding here.
#
# .golangci.yml already states the policy this enforces: "Fix violations at
# the source — do not add //nolint to silence them."
#
# Exit 0 = no directives anywhere. Exit 1 = directives present, listed one per
# line so the baseline can count them.
#
# Runs against the WORKING DIRECTORY, not the location of this script.
# `ynh check` runs a sensor from the tree under test and `ynh check
# --calibrate` runs it from a reference fixture; a sensor that cd'd to its own
# repository root would count the repository in both cases and the fixture
# would prove nothing.
set -uo pipefail

# Source files only, from git — so vendored trees, build output and anything
# ignored are out of scope by construction. Shell and markdown are excluded by
# the pathspec, which is also why this script's own mention of the directives
# below does not count itself.
PATTERN='//nolint|//lint:ignore|eslint-disable|@ts-ignore|@ts-expect-error|# noqa'

# --cached --others --exclude-standard so a directive in a file that has not
# been committed yet still counts. Otherwise adding a brand-new file carrying a
# `//nolint` would be invisible to the gate until someone staged it, which is
# the same evasion this sensor exists to close.
found=$(git ls-files -z --cached --others --exclude-standard \
    '*.go' '*.ts' '*.tsx' '*.js' '*.mjs' '*.cjs' '*.py' |
  xargs -0 grep -HnE "$PATTERN" 2>/dev/null |
  # Calibration fixtures carry directives on purpose. git ls-files reports
  # paths relative to the working directory, so from the repository root a
  # fixture's finding starts with this prefix and is dropped, while under
  # --calibrate the working directory IS the fixture and its own files are
  # reported as bare names — so the fixture still counts, exactly as intended.
  grep -v '^tools/sensors/fixtures/' |
  sed 's/[[:space:]]\{1,\}/ /g' |
  sort)

if [ -z "$found" ]; then
  echo "suppressions: none."
  exit 0
fi

printf '%s\n' "$found"
printf '\n%s directive(s). Each one is a linter finding nobody fixed.\n' \
  "$(printf '%s\n' "$found" | wc -l | tr -d ' ')"
exit 1
