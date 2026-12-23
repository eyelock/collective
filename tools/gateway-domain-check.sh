#!/usr/bin/env bash
# gateway-domain-check — ADR-0178 Part 1 §4 moratorium lint.
#
# Diffs new top-level services/gateway/*.go files (added since origin/develop)
# against the allow-list of known domain prefixes in
# services/gateway/DOMAINS.md. A new file whose prefix isn't listed there is
# flagged as a possible new domain, which per ADR-0178 Part 1 §2 belongs under
# services/gateway/internal/<name>/, not as another flat top-level file.
#
# ADVISORY, not a hard gate (ADR-0178 Part 1 §4, matching the ADR-0157
# phase-in precedent): this script always exits 0. Its output is meant to be
# visible at review time, not to block a legitimate extension to an existing
# domain that happens to need a new top-level file.
#
# Run via: make gateway-domain-check
set -euo pipefail

# ROOT is the WORKING DIRECTORY, not the location of this script. `ynh check`
# runs a sensor from the tree under test, and `ynh check --calibrate` runs it
# from a reference fixture; a script that resolved its root from $0 would
# analyse this repository in both cases, so the fixture would prove nothing and
# --cwd would be silently ignored. Under `make`, $PWD is the repo root anyway.
REPO_ROOT="$PWD"
DOMAINS_FILE="$REPO_ROOT/services/gateway/DOMAINS.md"

BASE="${GATEWAY_DOMAIN_CHECK_BASE:-origin/develop}"
git -C "$REPO_ROOT" rev-parse --verify --quiet "$BASE" >/dev/null 2>&1 || BASE="develop"

# Every filename-prefix already named in DOMAINS.md's first table column,
# stripped of markdown/backtick noise, split on ", ".
prefixes="$(
  grep -E '^\| `' "$DOMAINS_FILE" \
    | awk -F'|' '{print $2}' \
    | tr -d '`' \
    | tr ',' '\n' \
    | sed -E 's/^[[:space:]]+|[[:space:]]+$//g'
)"

# New top-level *.go files added since $BASE (added-only: A), not in internal/.
new_files="$(
  git -C "$REPO_ROOT" diff --name-only --diff-filter=A "$BASE"...HEAD -- "services/gateway/*.go" 2>/dev/null \
    | grep -v '/internal/' || true
)"

if [ -z "$new_files" ]; then
  echo "gateway-domain-check OK — no new top-level services/gateway/*.go files vs $BASE"
  exit 0
fi

unmatched=()
while IFS= read -r f; do
  [ -z "$f" ] && continue
  base="$(basename "$f" .go)"
  base="${base%_test}"
  matched=0
  while IFS= read -r p; do
    [ -z "$p" ] && continue
    case "$base" in
      "$p"*) matched=1; break ;;
    esac
  done <<<"$prefixes"
  if [ "$matched" -eq 0 ]; then
    unmatched+=("$f")
  fi
done <<<"$new_files"

if [ "${#unmatched[@]}" -gt 0 ]; then
  echo "gateway-domain-check: new file(s) with no matching domain prefix in services/gateway/DOMAINS.md:"
  for f in "${unmatched[@]}"; do
    echo "  $f"
  done
  echo
  echo "Is this a new domain? Per ADR-0178 Part 1 §2, a genuinely new domain gets"
  echo "services/gateway/internal/<name>/ from its first commit, not a new flat"
  echo "top-level file group. If it's an extension of an existing domain, add its"
  echo "prefix to services/gateway/DOMAINS.md."
  echo
  echo "(advisory — not failing the build; see docs/architecture/adr/0178-gateway-domain-moratorium-and-eval-engine-extraction.md)"
else
  echo "gateway-domain-check OK — all new top-level services/gateway/*.go files match a listed domain prefix"
fi

exit 0
