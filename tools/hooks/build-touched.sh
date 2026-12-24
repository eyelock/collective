#!/usr/bin/env bash
# build-touched — after_tool hook for Edit/Write tools.
#
# Detects the language of the touched file from the tool input and runs the
# appropriate fast build/typecheck for just that surface. Keeps the agent
# from producing a non-compiling change between turns. Used by the `strict`,
# `coverage`, `factory` and `security` profiles.
#
# Exit 0 = continue. Exit 2 = reject with stderr shown to the agent.
set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
ROOT=$(cd "$HERE/../.." && pwd)

input=$(cat)
path=$(echo "$input" | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d.get("tool_input",{}).get("file_path",""))' 2>/dev/null || true)
[ -z "$path" ] && exit 0

case "$path" in
  *.go)
    # Find the owning go.mod and build just that module.
    cur=$(dirname "$path")
    while [ "$cur" != "/" ] && [ ! -f "$cur/go.mod" ]; do
      cur=$(dirname "$cur")
    done
    if [ -f "$cur/go.mod" ]; then
      out=$( (cd "$cur" && go build ./...) 2>&1 ) || {
        echo "build-touched: go build failed in $cur" >&2
        echo "$out" >&2
        exit 2
      }
    fi
    ;;
  *.ts|*.tsx)
    # Concierge typecheck — only if it lives under services/concierge.
    case "$path" in
      "$ROOT"/services/concierge/*)
        out=$( (cd "$ROOT/services/concierge" && pnpm exec tsc --noEmit) 2>&1 ) || {
          echo "build-touched: tsc failed" >&2
          echo "$out" >&2
          exit 2
        }
        ;;
    esac
    ;;
  *.html)
    # Template parse check via the web service — only if it lives under
    # services/web/templates. Skip silently otherwise.
    case "$path" in
      "$ROOT"/services/web/templates/*)
        out=$( (cd "$ROOT/services/web" && go build ./...) 2>&1 ) || {
          echo "build-touched: web service won't compile (template likely)" >&2
          echo "$out" >&2
          exit 2
        }
        ;;
    esac
    ;;
esac

exit 0
