#!/usr/bin/env bash
# Offline tests for release-lib.sh and the release workflow's helper scripts. No
# network, no Docker. Run: ./release-lib.test.sh
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
PASS=0; FAIL=0
ok()    { printf '  ok   %s\n' "$*"; PASS=$((PASS+1)); }
bad()   { printf '  FAIL %s\n' "$*" >&2; FAIL=$((FAIL+1)); }
check() { if eval "$2"; then ok "$1"; else bad "$1 — assertion failed: $2"; fi; }

WORK="$(mktemp -d)"
trap 'rm -rf "${WORK:?}"' EXIT
export COLLECTIVE_RELEASE_MANIFEST_DIR="$WORK/releases"
# shellcheck source=release-lib.sh
. "$HERE/release-lib.sh"

echo "== version format =="
for v in v0.9.1 v1.0.0 v10.20.30 v0.6.0-rc.1 v0.6.0-beta.2 v0.6.0-alpha.0; do
  check "accepts $v" "is_release_version $v"
done
for v in "" main dev 0.9.1 v0.9 v0.9.1.1 v01.2.3 v0.9.1-rc v0.9.1-x.1 'v0.9.1/..' 'v0.9.1?x' 'v0.9.1 ' $'v0.9.1\nmain'; do
  check "rejects $(printf '%q' "$v")" "! is_release_version $(printf '%q' "$v")"
done

echo "== unsigned releases =="
for v in v0.0.1 v0.8.999 v0.9.0-rc.1 v0.9.1 v1.0.0; do check "$v needs a manifest" "release_needs_manifest $v"; done
check "v0.9.0 predates manifests" "! release_needs_manifest v0.9.0"
check "v0.9.0 is pinned to its commit" "[ \"\$(release_unsigned_commit v0.9.0)\" = 1bb965a6a9b5d1f753ee512eba56f01ce073d09a ]"

echo "== release branches =="
REPO="$WORK/repo"
git init -q -b main "$REPO"
commit() { git -C "$REPO" -c user.name=t -c user.email=t@example.test -c commit.gpgsign=false commit -q --allow-empty -m "$1"; git -C "$REPO" rev-parse HEAD; }
ON_MAIN="$(commit a)"
git -C "$REPO" update-ref refs/remotes/origin/main "$ON_MAIN"
ON_DEVELOP="$(commit b)"
git -C "$REPO" update-ref refs/remotes/origin/develop "$ON_DEVELOP"
git -C "$REPO" checkout -q -b fix "$ON_MAIN"
ON_HOTFIX="$(commit c)"
git -C "$REPO" update-ref refs/remotes/origin/hotfix/x "$ON_HOTFIX"
git -C "$REPO" checkout -q -b other "$ON_MAIN"
ELSEWHERE="$(commit d)"
ref_ok() { (cd "$REPO" && "$ROOT/tools/release-check-ref.sh" "$1" "$2" >/dev/null 2>&1); }
check "stable on main"                 "ref_ok v1.0.0 $ON_MAIN"
check "stable on develop only refused" "! ref_ok v1.0.0 $ON_DEVELOP"
check "stable elsewhere refused"       "! ref_ok v1.0.0 $ELSEWHERE"
check "rc on develop"                  "ref_ok v1.0.0-rc.1 $ON_DEVELOP"
check "rc on a hotfix branch"          "ref_ok v1.0.0-rc.1 $ON_HOTFIX"
check "rc elsewhere refused"           "! ref_ok v1.0.0-rc.1 $ELSEWHERE"
check "bad version refused"            "! ref_ok v1 $ON_MAIN"

echo "== announcement =="
git -C "$REPO" tag v1.0.0 "$ON_MAIN"
STUBS="$WORK/bin"; mkdir -p "$STUBS"
printf '#!/usr/bin/env bash\nexit 0\n' >"$STUBS/gh"
announce() {
  printf '#!/usr/bin/env bash\n%s\n' "$1" >"$STUBS/curl"
  chmod +x "$STUBS"/*
  (cd "$REPO" && PATH="$STUBS:$PATH" TAG=v1.0.0 ANNOUNCE_GATEWAY_URL=https://x.invalid ANNOUNCE_TOKEN=t \
    bash "$ROOT/tools/announce-release.sh" >/dev/null 2>&1)
}
check "unreachable gateway is not fatal"  "announce 'printf \"\\n000\"; exit 7'"
check "unreadable response is not fatal"  "announce 'printf \"<html>\\n200\"'"

echo "== manifest =="
DIGESTS="$WORK/digests"; mkdir -p "$DIGESTS"
D="sha256:$(printf 'a%.0s' {1..64})"
SHA="$(printf 'b%.0s' {1..40})"
NAMES="$(awk '$1 == "-" && $2 == "service:" { print $3 }' "$ROOT/.github/workflows/release.yml")"
for n in $NAMES; do echo "$D" >"$DIGESTS/$n"; done
build() { RELEASE_WORKFLOW="$ROOT/.github/workflows/release.yml" "$ROOT/tools/release-manifest.sh" v1.0.0 "$SHA" "$DIGESTS"; }
mkdir -p "$RELEASE_MANIFEST_DIR"
MANIFEST="$(release_manifest_file v1.0.0)"
build >"$MANIFEST"
COUNT="$(echo "$NAMES" | wc -l | tr -d ' ')"
check "lists every built image" "[ \"\$(jq '.images | length' $MANIFEST)\" -eq $COUNT ]"
check "is well formed"          "release_check_manifest $MANIFEST v1.0.0"
check "is for its own version"  "! release_check_manifest $MANIFEST v1.0.1"
rm "${DIGESTS:?}/web"
check "a missing digest fails"  "! build >/dev/null 2>&1"

echo "== image references =="
check "by digest with a manifest" "[ \"\$(release_image web v1.0.0)\" = ghcr.io/eyelock/collective-web@$D ]"
check "by tag without one"        "[ \"\$(release_image web v0.9.0)\" = ghcr.io/eyelock/collective-web:v0.9.0 ]"
check "unknown image fails"       "! release_image nothing v1.0.0 >/dev/null 2>&1"
for f in compose.channel.yml compose.yml compose.infra.yml; do
  overlay="$(release_pin_overlay v1.0.0 "$HERE/$f")"
  want="$(grep -c 'image: ${COLLECTIVE_IMAGE_PREFIX' "$HERE/$f")"
  got="$(printf '%s\n' "$overlay" | grep -c "@$D")"
  check "$f: every release image pinned ($want)" "[ $got -eq $want ]"
done

printf '\n%s passed, %s failed\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ]
