#!/usr/bin/env bash
# Generate (or check) docs/architecture/adr/INDEX.md — a derived, flat index of
# every ADR: number, title, status, supersedes, superseded-by. The ADR files
# themselves are the single source of truth; this index is regenerated from
# their headers, never hand-edited.
#
#   tools/adr-index.sh            regenerate INDEX.md in place
#   tools/adr-index.sh --check    fail if two ADRs share a number, or if
#                                 INDEX.md is stale vs the ADR files (CI gate)
#
# Wired as `make adr-index` / `make adr-index-check`.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ADR_DIR="$ROOT/docs/architecture/adr"
INDEX="$ADR_DIR/INDEX.md"

# --- collision gate ---------------------------------------------------------
# Two files sharing a NNNN prefix is a hard error (the reason this tool exists).
check_unique() {
  local dups
  dups="$(cd "$ADR_DIR" && ls -1 [0-9][0-9][0-9][0-9]-*.md 2>/dev/null \
            | sed -E 's/^([0-9]{4}).*/\1/' | sort | uniq -d || true)"
  if [ -n "$dups" ]; then
    echo "ERROR: duplicate ADR number(s) — two files share a prefix:" >&2
    local n
    for n in $dups; do
      echo "  $n:" >&2
      (cd "$ADR_DIR" && ls -1 "$n"-*.md | sed 's/^/    /') >&2
    done
    echo "Renumber the less-referenced ADR to the next free number and leave a" >&2
    echo "'Formerly numbered' note (see docs/architecture/adr/README.md)." >&2
    return 1
  fi
}

# --- field extraction -------------------------------------------------------
# Title: first "# " line, minus the "ADR-NNNN — " prefix.
adr_title() {
  awk '/^# /{ sub(/^# +/,""); sub(/^ADR[- ]?[0-9]{4} *[:—–-]* */,""); print; exit }' "$1"
}

# Status: first "**Status...**" line (any list/prefix), else the line under a
# "## Status" heading. Normalised to one trimmed line.
adr_status() {
  awk '
    /\*\*Status/ {
      s=$0
      sub(/^.*\*\*Status:?\*\*/,"",s); sub(/^[: ]+/,"",s)
      gsub(/`/,"",s); sub(/[[:space:]]+$/,"",s)
      print s; exit
    }
    /^##[[:space:]]+Status/ { grab=1; next }
    grab && NF { sub(/[[:space:]]+$/,""); print; exit }
  ' "$1"
}

# A "**Field:** value" header line, trimmed; "" if absent or the em-dash placeholder.
adr_field() {
  awk -v key="$2" '
    $0 ~ ("\\*\\*" key ":?\\*\\*") {
      s=$0; sub(("^.*\\*\\*" key ":?\\*\\*"),"",s); sub(/^[: ]+/,"",s)
      sub(/[[:space:]]+$/,"",s); print s; exit
    }' "$1"
}

# Cell-safe: collapse whitespace, escape pipes, blank -> em-dash.
cell() {
  local v; v="$(printf '%s' "$1" | tr '\n' ' ' | sed -E 's/  +/ /g; s/^ +//; s/ +$//; s/\|/\\|/g')"
  case "$v" in ""|"—"|"-") v="—";; esac
  printf '%s' "$v"
}

generate() {
  local count
  count="$(cd "$ADR_DIR" && ls -1 [0-9][0-9][0-9][0-9]-*.md 2>/dev/null | wc -l | tr -d ' ')"
  {
    echo "# ADR Index"
    echo
    echo "<!-- GENERATED FILE — do not edit by hand. Run \`make adr-index\` to regenerate."
    echo "     Source of truth is each ADR's own header; this is a derived view."
    echo "     This is the authoritative ADR ledger — README.md holds process/guardrails only. -->"
    echo
    echo "Derived from the ADR headers in this directory ($count records). Regenerate with"
    echo "\`make adr-index\`; CI fails (\`make adr-index-check\`) on a duplicate number or a stale index."
    echo
    echo "| # | Title | Status | Supersedes | Superseded by |"
    echo "|---|---|---|---|---|"
    local f base num
    for f in "$ADR_DIR"/[0-9][0-9][0-9][0-9]-*.md; do
      base="$(basename "$f")"
      num="${base:0:4}"
      printf '| [%s](./%s) | %s | %s | %s | %s |\n' \
        "$num" "$base" \
        "$(cell "$(adr_title "$f")")" \
        "$(cell "$(adr_status "$f")")" \
        "$(cell "$(adr_field "$f" Supersedes)")" \
        "$(cell "$(adr_field "$f" 'Superseded by')")"
    done
  } > "$1"
}

case "${1:-}" in
  --check)
    check_unique
    tmp="$(mktemp)"; trap 'rm -f "$tmp"' EXIT
    generate "$tmp"
    if ! diff -u "$INDEX" "$tmp" >/dev/null 2>&1; then
      echo "ERROR: docs/architecture/adr/INDEX.md is stale. Run 'make adr-index' and commit." >&2
      diff -u "$INDEX" "$tmp" >&2 || true
      exit 1
    fi
    echo "ADR index OK: numbers unique, INDEX.md current."
    ;;
  ""|--write)
    check_unique
    generate "$INDEX"
    echo "Wrote $INDEX"
    ;;
  *)
    echo "usage: tools/adr-index.sh [--check|--write]" >&2; exit 2;;
esac
