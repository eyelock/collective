#!/usr/bin/env bash
# guard-bash — before_tool hook for Bash invocations.
#
# Reads the tool input from stdin (Claude Code hook contract), inspects the
# command string, and blocks a small denylist of obviously-destructive
# commands. The block message tells the agent *what to do instead* — per
# OpenAI's harness-engineering guidance, hook errors must carry agent-
# legible remediation, not just "denied".
#
# Exit 0 = allow. Exit 2 = block with stderr shown to the agent.
set -uo pipefail

input=$(cat)
command=$(echo "$input" | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d.get("tool_input",{}).get("command",""))' 2>/dev/null || true)

# Patterns we never want the agent running on the host repo.
case "$command" in
  *"rm -rf /"*|*"rm -rf ~"*|*"rm -rf \$HOME"*)
    cat >&2 <<EOF
guard-bash blocked: filesystem-wide rm -rf detected.
If you meant to clean a build artifact, target the specific path instead
(e.g. \`rm -rf tmp/\` or \`make clean\`).
EOF
    exit 2
    ;;
  *"git push"*)
    # Force-push policy: --force-with-lease / --force-if-includes are allowed
    # (they refuse to overwrite remote commits you have not fetched, so they
    # cannot silently clobber another push); bare --force / -f are not. Match on
    # tokens so --force-with-lease is not caught by a naive "--force" substring.
    read -ra _gp_toks <<<"$command"
    for _tok in "${_gp_toks[@]}"; do
      case "$_tok" in
        --force|-f)
          cat >&2 <<EOF
guard-bash blocked: bare force-push (--force / -f) detected.
Use --force-with-lease instead — it refuses to overwrite remote commits you
have not fetched, so it cannot silently clobber another push.
EOF
          exit 2
          ;;
      esac
    done
    ;;
  *"git reset --hard "*HEAD*~*)
    # Allow soft resets but flag hard resets through HEAD~N.
    cat >&2 <<EOF
guard-bash blocked: \`git reset --hard\` through history.
This loses uncommitted work. Use \`git revert <SHA>\` for an accepted
commit, or \`git stash\` + targeted edits for in-flight changes.
EOF
    exit 2
    ;;
esac

exit 0
