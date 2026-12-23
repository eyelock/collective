#!/usr/bin/env bash
# reap-worktrees.sh — remove worktrees whose work has LANDED, and nothing else.
#
#   tools/reap-worktrees.sh            # report what would be reaped (default)
#   tools/reap-worktrees.sh --reap     # actually remove + delete branches
#
# A worktree is reaped ONLY when ALL of:
#   - its tree is clean (no uncommitted/untracked changes),
#   - it is not the current worktree and not the main checkout,
#   - its branch is dead: EITHER a PR from it merged (gh) OR it has zero
#     commits that aren't already on origin/develop.
# Dirty, locked-with-changes, open-PR, and unique-commit worktrees are always
# left alone and listed with the reason. Grew out of the 2026-07 sprawl: 42
# worktrees, 16 of them dead — nothing reaped merged work automatically.
set -euo pipefail

MODE="${1:-report}"
ROOT="$(git rev-parse --path-format=absolute --git-common-dir)/.."
ROOT="$(cd "$ROOT" && pwd)"
SELF="$(git rev-parse --show-toplevel)"

command -v gh >/dev/null || { echo "needs gh (PR merge state)"; exit 1; }
git -C "$ROOT" fetch origin --quiet

reaped=0 kept=0
git -C "$ROOT" worktree list --porcelain | awk '/^worktree /{print $2}' | while IFS= read -r wt; do
  [ "$wt" = "$ROOT" ] && continue
  [ "$wt" = "$SELF" ] && { echo "KEEP  $wt  (current worktree)"; continue; }
  br="$(git -C "$wt" branch --show-current 2>/dev/null || true)"
  [ -n "$br" ] || { echo "KEEP  $wt  (detached HEAD — inspect by hand)"; continue; }
  dirty="$(git -C "$wt" status --porcelain 2>/dev/null | head -1)"
  [ -n "$dirty" ] && { echo "KEEP  $wt  ($br: uncommitted changes)"; continue; }
  open_pr="$(gh pr list --head "$br" --state open --json number -q '.[0].number' 2>/dev/null || true)"
  [ -n "$open_pr" ] && { echo "KEEP  $wt  ($br: open PR #$open_pr)"; continue; }
  merged_pr="$(gh pr list --head "$br" --state merged --json number -q '.[0].number' 2>/dev/null || true)"
  unique="$(git -C "$ROOT" log --oneline "origin/develop..$br" 2>/dev/null | wc -l | tr -d ' ')"
  if [ -z "$merged_pr" ] && [ "$unique" != "0" ]; then
    echo "KEEP  $wt  ($br: $unique unmerged commit(s), no PR)"
    continue
  fi
  reason="${merged_pr:+PR #$merged_pr merged}"; reason="${reason:-no unique commits}"
  if [ "$MODE" = "--reap" ]; then
    git -C "$ROOT" worktree unlock "$wt" >/dev/null 2>&1 || true
    git -C "$ROOT" worktree remove "$wt"
    git -C "$ROOT" branch -D "$br" >/dev/null
    echo "REAPED $wt  ($br: $reason)"
  else
    echo "WOULD-REAP $wt  ($br: $reason) — run with --reap"
  fi
done
git -C "$ROOT" worktree prune
