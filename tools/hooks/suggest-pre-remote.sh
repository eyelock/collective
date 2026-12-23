#!/usr/bin/env bash
# suggest-pre-remote — before_tool hook for Bash invocations.
#
# When the about-to-run Bash command is a `git push`, emits a suggestion
# on stdout (which Claude Code surfaces as context to the agent) to
# invoke the pre-remote sub-agent first. Non-blocking — always exits 0.
#
# This is a HINT, not a guard. guard-bash.sh handles outright denials
# (force-push, rm -rf /, etc). This hook just nudges toward running
# the safety checks before publishing.
set -uo pipefail

input=$(cat)
command=$(echo "$input" | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d.get("tool_input",{}).get("command",""))' 2>/dev/null || true)

case "$command" in
  *"git push"*)
    cat <<EOF
HINT: a \`git push\` is about to run. Consider invoking the @pre-remote
sub-agent first — it'll run build + per-service tests, scan for secrets
and accidental binaries, sanity-check the branch, and warn if you're
pushing during working hours. Costs about 30s, catches the kind of
mistake that's annoying to clean up after the fact.

If this push is intentional and you've already run those checks (or
the push is to a local-only branch), proceed.
EOF
    ;;
esac

exit 0
