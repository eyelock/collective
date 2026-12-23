#!/usr/bin/env bash
# after-edit-sensor — Claude Code after_tool hook for Edit/Write.
#
# Bridges YNH's sensor surface into the active Claude Code runtime
# (since YNH isn't currently driving the loop). On every Edit/Write,
# runs a FAST sanity check on the touched file:
#
#   .go         → go build + go vet in the owning module (the build + lint
#                 sensors, scoped to one package — cheap enough to run
#                 after every edit)
#   .ts/.tsx    → tsc --noEmit in the owning pnpm workspace
#   .sql        → no-op (we don't have a local SQL linter wired)
#   .html       → no-op (htmx; runtime catches errors)
#   .md/.json/* → no-op
#
# Exit 2 (with stderr) = Claude Code shows the failure and blocks me from
#                        moving on without addressing it.
# Exit 0               = continue.
#
# Heavier sensors (full unit-test suite, coverage, web-health, e2e-status)
# run on the on-stop hook — too expensive per-edit.
set -uo pipefail

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
ROOT=$(cd "$HERE/../.." && pwd)

input=$(cat)
path=$(echo "$input" | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d.get("tool_input",{}).get("file_path",""))' 2>/dev/null || true)
[ -z "$path" ] && exit 0

# Normalise relative to ROOT — Edit tool sometimes hands us absolute paths.
case "$path" in
  "$ROOT"/*) rel="${path#$ROOT/}" ;;
  /*)        rel="$path" ;;
  *)         rel="$path" ;;
esac

# Find the owning module by walking up from the file's directory.
owning_dir() {
  local p="$1" marker="$2"
  p=$(cd "$(dirname "$p")" 2>/dev/null && pwd) || return 1
  while [ "$p" != "/" ] && [ "$p" != "$ROOT" ]; do
    [ -f "$p/$marker" ] && { echo "$p"; return 0; }
    p=$(dirname "$p")
  done
  [ "$p" = "$ROOT" ] && [ -f "$ROOT/$marker" ] && { echo "$ROOT"; return 0; }
  return 1
}

case "$rel" in
  *.go)
    mod=$(owning_dir "$path" "go.mod") || { exit 0; }

    # New (untracked) modules are being bootstrapped — a multi-file package
    # can't compile until all its files exist. Skip the full build and do a
    # syntax-only check (gofmt -e) instead. Once the module is committed it
    # gets the full build+vet on every subsequent edit.
    if ! git -C "$mod" ls-files --error-unmatch "$mod/go.mod" > /dev/null 2>&1; then
      # stderr only: gofmt prints the full formatted source of every file to
      # stdout, which must never reach the hook error (context blowout).
      if ! syntax_out=$(cd "$mod" && gofmt -e . 2>&1 >/dev/null); then
        syntax_out=$(printf '%s' "$syntax_out" | head -c 4000)
        cat >&2 <<EOF
after-edit-sensor (syntax): touched $rel — gofmt syntax check failed in $mod

$syntax_out

Fix the syntax error before continuing.
EOF
        exit 2
      fi
      exit 0
    fi

    # Modules outside go.work (e.g. tools/demo-seed) need GOWORK=off or the
    # workspace resolver rejects them. Check membership by looking for the
    # module's relative path in go.work's use() block.
    mod_rel="${mod#$ROOT/}"
    gowork_flag=""
    if ! grep -qE "^\s+\./${mod_rel}\s*$" "$ROOT/go.work" 2>/dev/null; then
      gowork_flag="GOWORK=off"
    fi

    # Committed module — must still compile. Suppress stdout; only stderr matters.
    if ! out=$(cd "$mod" && env $gowork_flag go build ./... 2>&1); then
      out=$(printf '%s' "$out" | head -c 4000)
      cat >&2 <<EOF
after-edit-sensor (build): touched $rel — build failed in $mod

$out

Fix the compile error before continuing. The build sensor is the cheapest
of YNH's sensors and we want every turn to end on a green build.
EOF
      exit 2
    fi
    if ! vet_out=$(cd "$mod" && env $gowork_flag go vet ./... 2>&1); then
      vet_out=$(printf '%s' "$vet_out" | head -c 4000)
      cat >&2 <<EOF
after-edit-sensor (lint): touched $rel — go vet reported:

$vet_out

Address (or explicitly silence) before continuing.
EOF
      exit 2
    fi
    # Format gate: catch gofmt drift on the touched file immediately so it
    # never accumulates to a push-time CI failure.
    if fmt_files=$(gofmt -s -l "$path" 2>&1) && [ -n "$fmt_files" ]; then
      cat >&2 <<EOF
after-edit-sensor (fmt): touched $rel — not gofmt-formatted.

Run: gofmt -s -w $rel
Or:  make fmt
EOF
      exit 2
    fi
    ;;

  *.ts|*.tsx)
    pkg=$(owning_dir "$path" "package.json") || { exit 0; }
    # Only run if there's a pnpm typecheck script; otherwise skip silently.
    if grep -q '"typecheck"' "$pkg/package.json" 2>/dev/null; then
      if ! out=$(cd "$pkg" && pnpm run typecheck 2>&1); then
        out=$(printf '%s' "$out" | head -c 4000)
        cat >&2 <<EOF
after-edit-sensor (typecheck): touched $rel — tsc reported:

$out

Fix the type error before continuing.
EOF
        exit 2
      fi
    fi
    # Format gate: catch Prettier drift on the touched file immediately.
    if ! fmt_out=$(cd "$ROOT" && pnpm exec prettier --log-level warn --check "$path" 2>&1); then
      cat >&2 <<EOF
after-edit-sensor (fmt): touched $rel — not Prettier-formatted.

Run: pnpm exec prettier --write $rel
Or:  make fmt
EOF
      exit 2
    fi
    ;;

  *)
    : # silent skip for anything else
    ;;
esac

exit 0
