#!/usr/bin/env bash
# release-check-ref.sh TAG SHA — refuse to build a release unless TAG is a
# well-formed version and SHA is on a branch releases are cut from: main for a
# stable release; main, develop or a hotfix/* branch for a pre-release, which is
# rehearsed on the edge channel before it reaches main. Needs full history and
# origin/* refs.
set -euo pipefail

# shellcheck source=../infra/prod/release-lib.sh
. "$(cd "$(dirname "$0")" && pwd)/../infra/prod/release-lib.sh"

TAG="${1:?usage: release-check-ref.sh TAG SHA}"
SHA="${2:?usage: release-check-ref.sh TAG SHA}"

is_release_version "$TAG" || { echo "ERROR: '$TAG' is not a release version (vX.Y.Z or vX.Y.Z-rc.N)" >&2; exit 1; }

branches=(refs/remotes/origin/main)
case "$TAG" in
  *-*)
    branches+=(refs/remotes/origin/develop)
    while IFS= read -r ref; do branches+=("$ref"); done \
      < <(git for-each-ref --format='%(refname)' refs/remotes/origin/hotfix)
    ;;
esac

for ref in "${branches[@]}"; do
  if git merge-base --is-ancestor "$SHA" "$ref" 2>/dev/null; then
    echo "$TAG ($SHA) is on ${ref#refs/remotes/origin/}"
    exit 0
  fi
done
echo "ERROR: $TAG ($SHA) is not on: ${branches[*]#refs/remotes/origin/}" >&2
exit 1
