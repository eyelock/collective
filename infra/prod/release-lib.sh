# shellcheck shell=bash
# Release verification, sourced by autoupdate.sh, deploy.sh, deploy-infra.sh,
# provision.sh, seed.sh and tools/release-check-ref.sh (ADR-0188).
#
# A release publishes release-manifest.json (version, commit, image digests) and
# its Sigstore bundle as GitHub Release assets. The updater verifies the pair and
# stores the manifest; every script that runs a release image then takes the
# digest from the stored manifest.

RELEASE_REPO="${COLLECTIVE_RELEASE_REPO:-eyelock/collective}"
RELEASE_MANIFEST_DIR="${COLLECTIVE_RELEASE_MANIFEST_DIR:-${COLLECTIVE_PROD_DIR:-/opt/collective}/releases}"
# The releases cut before manifests, each with its commit. Only these deploy
# without one; their box scripts are taken from the commit, not the tag. A release
# made before this workflow is in place must be added here.
RELEASE_UNSIGNED="v0.9.0=1bb965a6a9b5d1f753ee512eba56f01ce073d09a"
RELEASE_COSIGN_IMAGE="ghcr.io/sigstore/cosign/cosign:v3.1.7@sha256:14c59b6bf8c81a92558aef3628978860e0ca4997797cff8d1bb363d61266134d"

# is_release_version V — vX.Y.Z, optionally -rc.N, -beta.N or -alpha.N.
is_release_version() {
  local n='(0|[1-9][0-9]*)'
  local re="^v$n\.$n\.$n(-(rc|beta|alpha)\.$n)?$"
  [[ "$1" =~ $re ]]
}

# release_unsigned_commit V — the commit of V, if V is in RELEASE_UNSIGNED.
release_unsigned_commit() {
  local entry
  for entry in $RELEASE_UNSIGNED; do
    if [ "${entry%%=*}" = "$1" ]; then
      printf '%s\n' "${entry#*=}"
      return 0
    fi
  done
  return 1
}

# release_needs_manifest V — true unless V is in RELEASE_UNSIGNED.
release_needs_manifest() { ! release_unsigned_commit "$1" >/dev/null; }

release_manifest_file() { printf '%s/%s.json' "$RELEASE_MANIFEST_DIR" "$1"; }

# release_image NAME TAG — the reference to run for image collective-NAME:
# by digest when a verified manifest is stored for TAG, else by tag.
release_image() {
  local name="$1" tag="$2" prefix="${COLLECTIVE_IMAGE_PREFIX:-ghcr.io/eyelock/collective-}" file digest
  file="$(release_manifest_file "$tag")"
  if [ -f "$file" ]; then
    digest="$(jq -r --arg n "$name" '.images[$n] // empty' "$file")"
    [ -n "$digest" ] || { echo "release manifest for $tag has no image '$name'" >&2; return 1; }
    printf '%s%s@%s' "$prefix" "$name" "$digest"
  else
    printf '%s%s:%s' "$prefix" "$name" "$tag"
  fi
}

# release_pin_overlay TAG COMPOSE_FILE... — print a compose overlay that sets
# every release image in the given files to its digest.
release_pin_overlay() {
  local tag="$1" svc name ref list
  shift
  list="$(awk '
    /^[^ #]/ { in_services = ($0 ~ /^services:/) }
    in_services && /^  [A-Za-z0-9_-]+:/ { svc = $1; sub(/:$/, "", svc) }
    in_services && /^    image: \$\{COLLECTIVE_IMAGE_PREFIX/ {
      name = $2
      sub(/^\$\{[^}]*\}/, "", name)
      sub(/:.*/, "", name)
      print svc, name
    }' "$@" | sort -u)"
  echo "services:"
  while read -r svc name; do
    [ -n "$svc" ] || continue
    ref="$(release_image "$name" "$tag")" || return 1
    printf '  %s:\n    image: %s\n' "$svc" "$ref"
  done <<<"$list"
}

# release_check_manifest FILE TAG — the content is for TAG and well formed.
release_check_manifest() {
  jq -e --arg v "$2" '
    .version == $v
    and (.commit | type == "string" and test("\\A[0-9a-f]{40}\\z"))
    and (.images | type == "object" and length > 0)
    and ([.images[] | type == "string" and test("\\Asha256:[0-9a-f]{64}\\z")] | all)
  ' "$1" >/dev/null 2>&1
}

# release_cosign DIR ARGS... — verify DIR's manifest against its bundle.
# COLLECTIVE_COSIGN replaces the containerised cosign.
release_cosign() {
  local dir="$1"
  shift
  local args=(verify-blob --certificate-oidc-issuer https://token.actions.githubusercontent.com "$@")
  if [ -n "${COLLECTIVE_COSIGN:-}" ]; then
    "$COLLECTIVE_COSIGN" "${args[@]}" --bundle "$dir/release-manifest.sigstore.json" "$dir/release-manifest.json"
  else
    docker run --rm --user "$(id -u):$(id -g)" -e HOME=/tmp -v "$dir:/release:ro" "$RELEASE_COSIGN_IMAGE" \
      "${args[@]}" --bundle /release/release-manifest.sigstore.json /release/release-manifest.json
  fi
}

# release_verify_signature DIR TAG — DIR holds release-manifest.json and its
# bundle. The signer must be this repository's release workflow, either run for
# TAG on the very commit the manifest names, or dispatched from main.
release_verify_signature() {
  local dir="$1" tag="$2" workflow commit
  workflow="^https://github\\.com/${RELEASE_REPO}/\\.github/workflows/release\\.yml@refs/"
  commit="$(jq -r .commit "$dir/release-manifest.json")"
  release_cosign "$dir" --certificate-identity-regexp "${workflow}tags/${tag//./\\.}\$" \
    --certificate-github-workflow-sha "$commit" \
    || release_cosign "$dir" --certificate-identity-regexp "${workflow}heads/main\$"
}

# release_on_branch CHANNEL SHA TOKEN — SHA is on a branch CHANNEL may run: main
# for prod; main, develop or hotfix/* for edge.
release_on_branch() {
  local channel="$1" sha="$2" api="https://api.github.com/repos/$RELEASE_REPO" base bases="main" status hotfixes
  local auth=(-H "Authorization: Bearer $3" -H "Accept: application/vnd.github+json")
  if [ "$channel" = edge ]; then
    hotfixes="$(curl -fsSL "${auth[@]}" "$api/git/matching-refs/heads/hotfix/" | jq -r '.[].object.sha')" || hotfixes=""
    bases="main develop $hotfixes"
  fi
  for base in $bases; do
    # "behind" or "identical": the branch already contains SHA.
    status="$(curl -fsSL "${auth[@]}" "$api/compare/$base...$sha?per_page=1" | jq -r .status)" || continue
    case "$status" in behind | identical) return 0 ;; esac
  done
  return 1
}

# release_fetch_manifest TAG TOKEN — download, verify and store TAG's manifest.
# Returns non-zero, storing nothing, unless every check passes.
release_fetch_manifest() {
  local tag="$1" token="$2" dir rc=0
  dir="$(mktemp -d)"
  _release_fetch_into "$tag" "$token" "$dir" || rc=1
  rm -rf "${dir:?}"
  return "$rc"
}

_release_fetch_into() {
  local tag="$1" token="$2" dir="$3" asset url
  local auth=(-H "Authorization: Bearer $token")
  curl -fsSL "${auth[@]}" -H "Accept: application/vnd.github+json" \
    "https://api.github.com/repos/$RELEASE_REPO/releases/tags/$tag" -o "$dir/release.json" \
    || { echo "no GitHub release for $tag" >&2; return 1; }
  for asset in release-manifest.json release-manifest.sigstore.json; do
    url="$(jq -r --arg n "$asset" '.assets[] | select(.name == $n) | .url' "$dir/release.json")"
    [ -n "$url" ] || { echo "release $tag has no asset $asset" >&2; return 1; }
    curl -fsSL "${auth[@]}" -H "Accept: application/octet-stream" "$url" -o "$dir/$asset" \
      || { echo "download of $asset for $tag failed" >&2; return 1; }
  done
  release_check_manifest "$dir/release-manifest.json" "$tag" \
    || { echo "release manifest for $tag is not well formed" >&2; return 1; }
  release_verify_signature "$dir" "$tag" || { echo "signature check failed for $tag" >&2; return 1; }
  mkdir -p "$RELEASE_MANIFEST_DIR"
  cp "$dir/release-manifest.json" "$(release_manifest_file "$tag")"
}
