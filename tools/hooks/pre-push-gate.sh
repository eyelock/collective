#!/usr/bin/env bash
# pre-push-gate — blocks git push until make fmt-check + make lint pass.
# Wired as a PreToolUse hook on Bash in .claude/settings.json.
#
# Exit 2 (with stderr) = Claude Code shows the error and blocks the push.
# Exit 0               = push proceeds.
set -uo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)

input=$(cat)
command=$(echo "$input" | python3 -c \
  'import json,sys; d=json.load(sys.stdin); print(d.get("tool_input",{}).get("command",""))' \
  2>/dev/null || true)

# Only gate on git push commands.
case "$command" in
  *"git push"*) : ;;
  *) exit 0 ;;
esac

# Format check — fast, pure static.
if ! fmt_out=$(cd "$ROOT" && make fmt-check 2>&1); then
  cat >&2 <<EOF
pre-push-gate: fmt-check FAILED — push blocked.

$fmt_out

Run 'make fmt' to auto-fix, re-stage, then retry.
EOF
  exit 2
fi

# Lint — golangci + tsc.
if ! lint_out=$(cd "$ROOT" && make lint 2>&1); then
  cat >&2 <<EOF
pre-push-gate: lint FAILED — push blocked.

$lint_out

Fix the issues above, then retry. If golangci reports stale worktree paths,
run: golangci-lint cache clean
EOF
  exit 2
fi

exit 0
