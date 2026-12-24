#!/usr/bin/env bash
# release-manifest.sh TAG SHA DIGEST_DIR — print release-manifest.json. DIGEST_DIR
# holds one file per published image, named after the image, containing its
# digest. Every image release.yml builds must be present.
set -euo pipefail

# shellcheck source=../infra/prod/release-lib.sh
. "$(cd "$(dirname "$0")" && pwd)/../infra/prod/release-lib.sh"

TAG="${1:?usage: release-manifest.sh TAG SHA DIGEST_DIR}"
SHA="${2:?}"
DIR="${3:?}"
WORKFLOW="${RELEASE_WORKFLOW:-.github/workflows/release.yml}"

images='{}'
while IFS= read -r name; do
  [ -s "$DIR/$name" ] || { echo "ERROR: no digest for image '$name'" >&2; exit 1; }
  images="$(jq -c --arg n "$name" --arg d "$(cat "$DIR/$name")" '.[$n] = $d' <<<"$images")"
done < <(awk '$1 == "-" && $2 == "service:" { print $3 }' "$WORKFLOW")

out="$(mktemp)"
trap 'rm -f "${out:?}"' EXIT
jq -n --arg v "$TAG" --arg c "$SHA" --argjson i "$images" '{version: $v, commit: $c, images: $i}' >"$out"
release_check_manifest "$out" "$TAG" || { echo "ERROR: manifest for $TAG is not well formed" >&2; exit 1; }
cat "$out"
