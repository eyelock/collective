#!/usr/bin/env bash
# Loosen the branch rulesets that block a security advisory merge, wait for the
# merge, then restore them and check the result against what was saved.
# Runbook: docs/runbooks/change/security-advisory-merge.md
#
# A human must approve every loosening: the script shows the change and asks, on a
# terminal, before it makes it. There is no flag to skip the question.
#
# Usage:
#   tools/advisory-merge.sh [options] BRANCH...
#   tools/advisory-merge.sh --restore STATE_DIR
#
#   BRANCH            every branch the advisory's pull requests target: the button
#                     merges them all at once
#   --dry-run         read and show the change; change nothing
#   --also ID         loosen this ruleset too (see the runbook before using it)
#   --timeout MIN     restore if no merge is seen after MIN minutes (default 15)
#   --repo OWNER/NAME default eyelock/collective
#
# Exit: 0 merged and restored; 2 no merge seen, restored; 1 error (read the output:
# it says whether the rulesets were restored).
#
# Runs on bash 3.2 (macOS). Needs gh (with admin on the repository) and jq.
set -euo pipefail

REPO=eyelock/collective
ADMIN_ROLE=5
POLL_SECS="${ADVISORY_MERGE_POLL_SECS:-10}"
TIMEOUT_MIN=15
DRY_RUN=0
RESTORE_DIR=""
STATE_DIR=""
ALSO=()
BRANCHES=()

die() { echo "advisory-merge: $*" >&2; exit 1; }
usage() { sed -n '2,/^set -euo/p' "$0" | sed '$d; s/^# \{0,1\}//'; }

while [ $# -gt 0 ]; do
  case "$1" in
    --dry-run) DRY_RUN=1 ;;
    --also) ALSO+=("${2:?--also needs a ruleset id}"); shift ;;
    # Checked here, before any change. 10# stops 08 being read as octal.
    --timeout) [[ "${2:-}" =~ ^[0-9]+$ ]] || die "--timeout needs a whole number of minutes, not '${2:-}'"
      TIMEOUT_MIN=$((10#$2)); shift ;;
    --repo) REPO="${2:?--repo needs OWNER/NAME}"; shift ;;
    --restore) RESTORE_DIR="${2:?--restore needs a state directory}"; shift ;;
    -h|--help) usage; exit 0 ;;
    -*) die "unknown option $1" ;;
    *) BRANCHES+=("$1") ;;
  esac
  shift
done

command -v gh >/dev/null || die "gh is required"
command -v jq >/dev/null || die "jq is required"

get_ruleset() { gh api "repos/$REPO/rulesets/$1"; }
put_bypass() { gh api -X PUT "repos/$REPO/rulesets/$1" --input - >/dev/null; }
# Everything in a ruleset that this script must leave as it found it.
normalise() { jq -S 'del(.updated_at, .current_user_can_bypass, ._links)'; }
show_bypass() { jq -c '[.bypass_actors[] | {actor_type, actor_id, bypass_mode}]'; }
loosened_bypass() {
  jq -c --argjson role "$ADMIN_ROLE" '{bypass_actors: (
    [.bypass_actors[] | select(.actor_type != "RepositoryRole" or .actor_id != $role)]
    + [{actor_id: $role, actor_type: "RepositoryRole", bypass_mode: "always"}])}'
}

# restore_from DIR: put back every saved bypass list and compare the whole ruleset.
# Carries on past a failure, so one bad ruleset does not leave the others loose.
restore_from() {
  local dir="$1" failed=0 f id try ok
  for f in "$dir"/ruleset-*.json; do
    [ -f "$f" ] || { echo "advisory-merge: no saved rulesets in $dir" >&2; return 1; }
    id="${f##*/ruleset-}"; id="${id%.json}"
    ok=0
    for try in 1 2 3; do
      if jq -c '{bypass_actors}' "$f" | put_bypass "$id" &&
         [ "$(get_ruleset "$id" | normalise)" = "$(normalise <"$f")" ]; then
        ok=1; break
      fi
      sleep "$try"
    done
    if [ "$ok" = 1 ]; then
      echo "restored and checked: ruleset $id, bypass $(show_bypass <"$f")"
    else
      echo "NOT RESTORED: ruleset $id. Saved copy: $f" >&2
      failed=1
    fi
  done
  if [ "$failed" = 1 ]; then
    echo "Restore it now: $0 --repo $REPO --restore $dir" >&2
    echo "Or by hand: https://github.com/$REPO/settings/rules" >&2
  fi
  return "$failed"
}

if [ -n "$RESTORE_DIR" ]; then
  restore_from "$RESTORE_DIR"
  exit
fi

[ ${#BRANCHES[@]} -gt 0 ] || { usage >&2; exit 1; }

# --- what would change -------------------------------------------------------
IDS=""
HEADS=()
for branch in "${BRANCHES[@]}"; do
  encoded="$(jq -rn --arg b "$branch" '$b|@uri')"
  head="$(gh api "repos/$REPO/git/ref/heads/$branch" | jq -r '.object.sha')" ||
    die "cannot read branch $branch"
  HEADS+=("$head")
  # Only rules that can block a merge; deletion and force-push rules stay as they are.
  found="$(gh api "repos/$REPO/rules/branches/$encoded" |
    jq -r '.[] | select(.type == "pull_request" or .type == "required_status_checks") | .ruleset_id')" ||
    die "cannot read the rules on $branch"
  IDS="$IDS $found"
done
IDS="$(echo "$IDS ${ALSO[*]+"${ALSO[*]}"}" | tr ' ' '\n' | sed '/^$/d' | sort -u)"
[ -n "$IDS" ] || die "no ruleset blocks a merge into ${BRANCHES[*]}; nothing to loosen"

STATE_DIR="${ADVISORY_MERGE_STATE_DIR:-${XDG_STATE_HOME:-$HOME/.local/state}/collective/advisory-merge/$(date -u +%Y%m%dT%H%M%SZ)-$$}"
if [ "$DRY_RUN" = 1 ]; then
  STATE_DIR="$(mktemp -d)"
  trap 'rm -rf "$STATE_DIR"' EXIT
else
  mkdir -p "$STATE_DIR"
fi

echo "Repository: $REPO"
echo "Branches:   ${BRANCHES[*]}"
for id in $IDS; do
  f="$STATE_DIR/ruleset-$id.json"
  get_ruleset "$id" >"$f" || die "cannot read ruleset $id"
  # GitHub leaves bypass_actors out for a caller who cannot edit the ruleset.
  jq -e 'has("bypass_actors")' "$f" >/dev/null ||
    die "ruleset $id came back without bypass_actors: you need admin on $REPO"
  # An 'always' bypass now means an earlier loosening was never restored: saving it
  # as the normal state would make it permanent.
  if jq -e --argjson role "$ADMIN_ROLE" 'any(.bypass_actors[];
      .actor_type == "RepositoryRole" and .actor_id == $role and .bypass_mode != "pull_request")' "$f" >/dev/null; then
    die "ruleset $id already lets admins bypass outside a pull request. Restore it first (runbook, 'Normal state')."
  fi
  echo
  echo "Ruleset $id ($(jq -r .name "$f"))"
  echo "  now:    $(show_bypass <"$f")"
  echo "  during: $(loosened_bypass <"$f" | show_bypass)"
done
echo

if [ "$DRY_RUN" = 1 ]; then
  echo "Dry run: nothing changed."
  exit 0
fi

# --- ask ---------------------------------------------------------------------
[ -t 0 ] || die "not a terminal: a human must approve the loosening here. Nothing changed."
echo "While this is in place, repository admins can push to these branches with no checks."
printf "A human approves this. Type 'loosen' to go ahead: "
read -r answer || answer=""
[ "$answer" = loosen ] || die "not approved; nothing changed"

# --- loosen, wait, restore ---------------------------------------------------
# shellcheck disable=SC2329  # called by the EXIT trap
finish() {
  local status=$?
  trap '' INT TERM HUP PIPE
  trap - EXIT
  set +e
  echo
  echo "Restoring..."
  restore_from "$STATE_DIR" || status=1
  exit "$status"
}
# Armed before the first change, so a failure half way through still restores.
trap finish EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'exit 129' HUP

echo "Saved state: $STATE_DIR"
for id in $IDS; do
  loosened_bypass <"$STATE_DIR/ruleset-$id.json" | put_bypass "$id" || die "could not loosen ruleset $id"
  echo "loosened: ruleset $id"
done

echo
echo "Now reload the advisory page, then press 'Merge pull request(s)'."
echo "Waiting up to $TIMEOUT_MIN minutes. Press Enter to stop waiting and restore now."

merged_into() { # BRANCH SHA_BEFORE
  [ "$(gh api "repos/$REPO/compare/$2...$1" 2>/dev/null |
    jq 'any(.commits[]; .commit.message | startswith("Merge commit from fork"))' 2>/dev/null)" = true ]
}

deadline=$((SECONDS + TIMEOUT_MIN * 60))
while [ "$SECONDS" -lt "$deadline" ]; do
  waiting=0
  i=0
  for branch in "${BRANCHES[@]}"; do
    merged_into "$branch" "${HEADS[$i]}" || waiting=1
    i=$((i + 1))
  done
  if [ "$waiting" = 0 ]; then
    echo "Merge seen on: ${BRANCHES[*]}"
    exit 0
  fi
  started=$SECONDS
  if read -r -t "$POLL_SECS" _; then break; fi
  # read returns at once on end-of-file; do not spin on the API.
  [ $((SECONDS - started)) -ge "$POLL_SECS" ] || sleep "$POLL_SECS"
done

echo "No merge seen on every branch. Check the advisory page: if it did merge, the rulesets need no more." >&2
exit 2
