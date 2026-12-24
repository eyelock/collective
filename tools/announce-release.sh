#!/usr/bin/env bash
# announce-release.sh — generate release notes from conventional commits, create
# a GitHub Release, and optionally post a discussion to the collective's
# announcement forum.
#
# Required env:
#   TAG               — the release tag, e.g. v0.5.26
#   PRERELEASE        — "true" | "false" (set by the resolve job)
#   GH_TOKEN          — GitHub token with contents:write (github.token in CI)
#
# Optional env (forum posting — each pair must be set to enable that channel's post).
# ADR-0163 split the box into a prod channel (stable releases) and an edge
# channel (RC candidates); ADR-0169 makes the forum post channel-aware:
#   ANNOUNCE_GATEWAY_URL       — prod-channel gateway, e.g. https://gateway.c1.collectives.eyelock.net
#                                Used for stable releases. The gateway fans out to
#                                every collective with motd_forum_id set AND channel='prod'.
#   ANNOUNCE_TOKEN             — bearer token matching RELEASE_ANNOUNCE_TOKEN on that gateway
#   ANNOUNCE_GATEWAY_URL_EDGE  — edge-channel gateway, e.g. https://gateway.c0.collectives.eyelock.net
#                                Used for pre-releases (edge is the only channel running them).
#   ANNOUNCE_TOKEN_EDGE        — bearer token matching RELEASE_ANNOUNCE_TOKEN on the edge gateway
# Neither pair configured — or the pair for this release's kind unconfigured — and
# the forum post is skipped; the GitHub Release is unaffected either way.

set -euo pipefail

TAG="${TAG:-}"
PRERELEASE="${PRERELEASE:-false}"

[[ -n "$TAG" ]] || { echo "ERROR: TAG env var required" >&2; exit 1; }

# ---------------------------------------------------------------------------
# 1. Determine the previous tag so we have a sensible commit range.
# ---------------------------------------------------------------------------

# For stable releases compare against the previous stable tag only.
# For pre-releases compare against any prior tag (rc, beta, stable).
if [[ "$PRERELEASE" == "true" ]]; then
  PREV_TAG=$(git tag --sort=-version:refname | grep -E '^v[0-9]' | grep -Fxv "$TAG" | head -1 || true)
else
  PREV_TAG=$(git tag --sort=-version:refname \
    | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' \
    | grep -Fxv "$TAG" | head -1 || true)
fi

if [[ -n "$PREV_TAG" ]]; then
  RANGE="${PREV_TAG}..${TAG}"
  echo "Comparing ${PREV_TAG}..${TAG}"
else
  # First ever tag — cap at 100 commits to avoid noise.
  RANGE="$TAG"
  echo "No previous tag found; scanning up to 100 commits from $TAG"
fi

# ---------------------------------------------------------------------------
# 2. Parse conventional commits into sections.
# ---------------------------------------------------------------------------

BREAKING=""
FEATS=""
FIXES=""

# git log with the range, one subject per line.
# For the first-release case we limit to 100 commits.
COMMIT_FLAGS=()
[[ -z "$PREV_TAG" ]] && COMMIT_FLAGS+=("--max-count=100")

re_breaking='^[a-z]+(\([^)]*\))?!: (.*)'
re_feat='^feat(\([^)]*\))?: (.*)'
re_fix='^fix(\([^)]*\))?: (.*)'

while IFS= read -r subject; do
  # BREAKING: feat! or fix! or any type with BREAKING CHANGE footer (we catch
  # the subject line variant only — footers require multi-line parsing).
  if [[ "$subject" =~ $re_breaking ]]; then
    BREAKING+="- ${BASH_REMATCH[2]}"$'\n'
  elif [[ "$subject" =~ $re_feat ]]; then
    FEATS+="- ${BASH_REMATCH[2]}"$'\n'
  elif [[ "$subject" =~ $re_fix ]]; then
    FIXES+="- ${BASH_REMATCH[2]}"$'\n'
  fi
  # chore, docs, refactor, style, test, build, ci — intentionally skipped.
done < <(git log --pretty=format:"%s" "${COMMIT_FLAGS[@]}" "$RANGE")

# ---------------------------------------------------------------------------
# 3. Assemble the markdown body.
# ---------------------------------------------------------------------------

BODY=""

if [[ -n "$BREAKING" ]]; then
  BODY+="## Breaking Changes"$'\n\n'"${BREAKING}"$'\n'
fi

if [[ -n "$FEATS" ]]; then
  BODY+="## What's New"$'\n\n'"${FEATS}"$'\n'
fi

if [[ -n "$FIXES" ]]; then
  BODY+="## Fixes"$'\n\n'"${FIXES}"$'\n'
fi

if [[ -z "$BODY" ]]; then
  BODY="Maintenance release — no user-facing changes."$'\n'
fi

if [[ -n "$PREV_TAG" ]]; then
  BODY+=$'\n'"**Full diff:** [\`${PREV_TAG}...${TAG}\`](../../compare/${PREV_TAG}...${TAG})"
fi

echo "--- Release notes ---"
printf '%s\n' "$BODY"
echo "---------------------"

# ---------------------------------------------------------------------------
# 4. Create the GitHub Release (idempotent — skip if it already exists).
# ---------------------------------------------------------------------------

if gh release view "$TAG" &>/dev/null 2>&1; then
  echo "GitHub Release $TAG already exists — skipping creation."
else
  PRE_FLAG=()
  [[ "$PRERELEASE" == "true" ]] && PRE_FLAG+=("--prerelease")

  gh release create "$TAG" \
    --title "$TAG" \
    --notes "$BODY" \
    "${PRE_FLAG[@]}"

  echo "GitHub Release $TAG created."
fi

# ---------------------------------------------------------------------------
# 5. Optionally post to collective MOTD forums via the gateway internal endpoint.
#    ADR-0169: stable releases target the prod-channel gateway; pre-releases
#    target the edge-channel gateway (edge is the only channel running an RC).
#    Skipped when the pair for this release's kind isn't configured.
#    Non-fatal — the GitHub Release is already created.
# ---------------------------------------------------------------------------

if [[ "$PRERELEASE" == "true" ]]; then
  GATEWAY_URL="${ANNOUNCE_GATEWAY_URL_EDGE:-}"
  TOKEN="${ANNOUNCE_TOKEN_EDGE:-}"
  RC_BANNER=$'_This is a pre-release, live on the demo (edge channel) only._\n\n'
else
  GATEWAY_URL="${ANNOUNCE_GATEWAY_URL:-}"
  TOKEN="${ANNOUNCE_TOKEN:-}"
  RC_BANNER=""
fi

if [[ -z "$GATEWAY_URL" || -z "$TOKEN" ]]; then
  echo "Skipping forum post — no gateway configured for this release kind."
  exit 0
fi

# Strip the Full diff line — Collective users don't have source access.
FORUM_BODY="${RC_BANNER}$(printf '%s' "$BODY" | grep -v '^\*\*Full diff:')"

POST_RESP=$(curl -s --max-time 60 -w "\n%{http_code}" -X POST \
  -H "Authorization: Bearer ${TOKEN}" \
  -H "Content-Type: application/json" \
  "${GATEWAY_URL}/v1/internal/release-announce" \
  -d "$(jq -n --arg tag "$TAG" --arg body "$FORUM_BODY" '{tag: $tag, body: $body}')") || true

HTTP_CODE=$(printf '%s' "$POST_RESP" | tail -1)
RESP_BODY=$(printf '%s' "$POST_RESP" | sed '$d')

if [[ "$HTTP_CODE" == "200" ]]; then
  POSTED=$(printf '%s' "$RESP_BODY" | jq -r '.posted // 0') || POSTED="?"
  SKIPPED=$(printf '%s' "$RESP_BODY" | jq -r '.skipped // 0') || SKIPPED="?"
  echo "Release announced to ${POSTED} collective(s) (${SKIPPED} skipped)."
else
  echo "WARNING: release-announce returned HTTP ${HTTP_CODE}: ${RESP_BODY}" >&2
fi
