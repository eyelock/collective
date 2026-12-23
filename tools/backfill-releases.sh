#!/usr/bin/env bash
# backfill-releases.sh — create GitHub Releases for tags that don't have one yet.
# Generates release notes from conventional commits using the same logic as
# announce-release.sh. Forum posting is intentionally skipped — this is notes only.
#
# Usage:
#   bash tools/backfill-releases.sh --dry-run   # preview what would be created
#   bash tools/backfill-releases.sh              # create the releases

set -euo pipefail

DRY_RUN=false
[[ "${1:-}" == "--dry-run" ]] && DRY_RUN=true

gen_notes() {
  local TAG="$1" PREV_TAG="$2"

  local BREAKING="" FEATS="" FIXES=""
  local COMMIT_FLAGS=()
  [[ -z "$PREV_TAG" ]] && COMMIT_FLAGS+=("--max-count=100")
  local RANGE="${PREV_TAG:+${PREV_TAG}..}${TAG}"

  local re_breaking='^[a-z]+(\([^)]*\))?!: (.*)'
  local re_feat='^feat(\([^)]*\))?: (.*)'
  local re_fix='^fix(\([^)]*\))?: (.*)'

  while IFS= read -r subject; do
    if [[ "$subject" =~ $re_breaking ]]; then
      BREAKING+="- ${BASH_REMATCH[2]}"$'\n'
    elif [[ "$subject" =~ $re_feat ]]; then
      FEATS+="- ${BASH_REMATCH[2]}"$'\n'
    elif [[ "$subject" =~ $re_fix ]]; then
      FIXES+="- ${BASH_REMATCH[2]}"$'\n'
    fi
  done < <(git log --pretty=format:"%s" "${COMMIT_FLAGS[@]}" "$RANGE")

  local BODY=""
  [[ -n "$BREAKING" ]] && BODY+="## Breaking Changes"$'\n\n'"$BREAKING"$'\n'
  [[ -n "$FEATS" ]]    && BODY+="## What's New"$'\n\n'"$FEATS"$'\n'
  [[ -n "$FIXES" ]]    && BODY+="## Fixes"$'\n\n'"$FIXES"$'\n'
  [[ -z "$BODY" ]]     && BODY="Maintenance release — no user-facing changes."$'\n'
  [[ -n "$PREV_TAG" ]] && BODY+=$'\n'"**Full diff:** [\`${PREV_TAG}...${TAG}\`](../../compare/${PREV_TAG}...${TAG})"

  printf '%s' "$BODY"
}

# Walk tags in ascending version order, tracking the previous tag as we go.
PREV=""
while IFS= read -r TAG; do
  if gh release view "$TAG" &>/dev/null 2>&1; then
    echo "skip  $TAG — release already exists"
    PREV="$TAG"
    continue
  fi

  NOTES=$(gen_notes "$TAG" "$PREV")

  PRE_FLAG=()
  [[ "$TAG" =~ -(rc|beta|alpha)\. ]] && PRE_FLAG+=("--prerelease")

  if [[ "$DRY_RUN" == "true" ]]; then
    echo ""
    echo "=== would create: $TAG ==="
    printf '%s\n' "$NOTES"
  else
    echo "creating $TAG..."
    gh release create "$TAG" --title "$TAG" --notes "$NOTES" "${PRE_FLAG[@]}"
  fi

  PREV="$TAG"
done < <(git tag --sort=version:refname | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$')
