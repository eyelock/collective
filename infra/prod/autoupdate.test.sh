#!/usr/bin/env bash
# Offline tests for autoupdate.sh's release checks. aws, curl, df and cosign are
# stubs; the deploy script in the fake tarball only records its call.
# Run: ./autoupdate.test.sh
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
PASS=0; FAIL=0
ok()    { printf '  ok   %s\n' "$*"; PASS=$((PASS+1)); }
bad()   { printf '  FAIL %s\n' "$*" >&2; FAIL=$((FAIL+1)); }
check() { if eval "$2"; then ok "$1"; else bad "$1 — assertion failed: $2"; fi; }

WORK="$(mktemp -d)"
trap 'rm -rf "${WORK:?}"' EXIT
BIN="$WORK/bin"; mkdir -p "$BIN"
SHA="$(printf 'b%.0s' {1..40})"
D="sha256:$(printf 'a%.0s' {1..64})"

cat >"$BIN/aws" <<'STUB'
#!/usr/bin/env bash
case "$*" in
  *"/collective/prod/DESIRED_VERSION"*) printf '%s' "$STUB_DESIRED" ;;
  *"/collective/edge/DESIRED_VERSION"*) printf '%s' "${STUB_EDGE:-}" ;;
  *GITHUB_DEPLOY_TOKEN*) printf 'token' ;;
  *) exit 1 ;;
esac
STUB
cat >"$BIN/curl" <<'STUB'
#!/usr/bin/env bash
out=""; url=""
while [ $# -gt 0 ]; do
  case "$1" in -o) out="$2"; shift ;; https://*) url="$1" ;; esac
  shift
done
echo "$url" >>"$STUB_DIR/curl.log"
case "$url" in
  */releases/tags/*)
    [ -f "$STUB_DIR/manifest" ] || exit 22
    printf '{"assets":[{"name":"release-manifest.json","url":"https://x/manifest"},{"name":"release-manifest.sigstore.json","url":"https://x/bundle"}]}' >"$out" ;;
  https://x/manifest) cp "$STUB_DIR/manifest" "$out" ;;
  https://x/bundle) echo '{}' >"$out" ;;
  */matching-refs/*) printf '[{"object":{"sha":"hotfixsha"}}]' ;;
  */compare/*)
    base="${url##*/compare/}"; base="${base%%...*}"
    case " ${STUB_ON:-main} " in *" $base "*) echo '{"status":"behind"}' ;; *) echo '{"status":"diverged"}' ;; esac ;;
  */tarball/*) cp "$STUB_DIR/release.tar.gz" "$out" ;;
esac
STUB
cat >"$BIN/cosign" <<'STUB'
#!/usr/bin/env bash
echo "$*" >>"$STUB_DIR/cosign.log"
# STUB_SIGNED_AT: a tag-run signature made on this commit.
if [ -n "${STUB_SIGNED_AT:-}" ]; then
  case "$*" in *"--certificate-github-workflow-sha $STUB_SIGNED_AT "*) exit 0 ;; *) exit 1 ;; esac
fi
exit "${STUB_COSIGN_RC:-0}"
STUB
printf '#!/usr/bin/env bash\nprintf "Use%%%%\\n10%%%%\\n"\n' >"$BIN/df"
chmod +x "$BIN"/*

mkdir -p "$WORK/tar/top/infra/prod"
cp "$HERE/release-lib.sh" "$WORK/tar/top/infra/prod/"
printf '#!/usr/bin/env bash\necho "$*" >>"%s/deploy.log"\n' "$WORK" >"$WORK/tar/top/infra/prod/deploy.sh"
printf '#!/usr/bin/env bash\n' >"$WORK/tar/top/infra/prod/gen-realms.sh"
tar -czf "$WORK/release.tar.gz" -C "$WORK/tar" top
echo "INSTALLATION_DOMAIN=example.test" >"$WORK/box.env"

# tick DESIRED — one updater run on a fresh box directory.
tick() {
  rm -rf "${WORK:?}/prod"
  rm -f "${WORK:?}/curl.log" "${WORK:?}/deploy.log" "${WORK:?}/cosign.log" "${WORK:?}/auto.log"
  mkdir -p "$WORK/prod"
  cp "$HERE/release-lib.sh" "$WORK/prod/"
  STUB_DIR="$WORK" STUB_DESIRED="$1" PATH="$BIN:$PATH" \
    COLLECTIVE_PROD_DIR="$WORK/prod" COLLECTIVE_AUTOUPDATE_LOG="$WORK/auto.log" \
    COLLECTIVE_BOX_ENV_FILE="$WORK/box.env" COLLECTIVE_COSIGN="$BIN/cosign" \
    "$HERE/autoupdate.sh" >/dev/null 2>&1 || true
}
manifest() { printf '{"version":"%s","commit":"%s","images":{"web":"%s"}}' "$1" "$SHA" "$D" >"$WORK/manifest"; }
deployed() { grep -q -- "--channel prod .*$1" "$WORK/deploy.log" 2>/dev/null; }
fetched()  { grep -q -- "$1" "$WORK/curl.log" 2>/dev/null; }

manifest v1.0.0
tick v1.0.0
check "verified release deploys"            "deployed v1.0.0"
check "scripts come from the signed commit" "fetched /tarball/$SHA"
check "manifest is stored"                  "[ -f $WORK/prod/releases/v1.0.0.json ]"
check "signer is pinned to the tag"         "grep -qF 'tags/v1\\.0\\.0$ --certificate-github-workflow-sha $SHA' $WORK/cosign.log"

STUB_SIGNED_AT="$SHA" tick v1.0.0
check "signed on the manifest's commit"     "deployed v1.0.0"
STUB_SIGNED_AT="$(printf 'c%.0s' {1..40})" tick v1.0.0
check "signed on another commit refused"    "! deployed v1.0.0 && ! fetched /tarball/"

for on in develop hotfixsha none; do
  STUB_ON="$on" tick v1.0.0
  check "prod refuses a commit on: $on"     "! deployed v1.0.0 && ! fetched /tarball/"
done

edge() { grep -q -- "--channel edge .*$1" "$WORK/deploy.log" 2>/dev/null; }
manifest v1.0.0-rc.1
for on in main develop hotfixsha; do
  STUB_ON="$on" STUB_EDGE=v1.0.0-rc.1 tick ""
  check "edge takes a commit on: $on"       "edge v1.0.0-rc.1"
done
STUB_ON=none STUB_EDGE=v1.0.0-rc.1 tick ""
check "edge refuses a commit elsewhere"     "! edge v1.0.0-rc.1"
manifest v1.0.0

STUB_COSIGN_RC=1 tick v1.0.0
check "bad signature does not deploy"       "! deployed v1.0.0 && ! fetched /tarball/"
check "bad signature stores nothing"        "[ ! -f $WORK/prod/releases/v1.0.0.json ]"

manifest v0.9.9
tick v1.0.0
check "another version's manifest refused"  "! deployed v1.0.0"

rm "${WORK:?}/manifest"
tick v1.0.0
check "no manifest does not deploy"         "! deployed v1.0.0 && ! fetched /tarball/"

tick v0.9.0
check "release before manifests deploys its pinned commit" "deployed v0.9.0 && fetched /tarball/1bb965a6a9b5d1f753ee512eba56f01ce073d09a"

tick v0.8.999
check "an unlisted old version is refused"  "! deployed v0.8.999 && ! fetched /tarball/"

for v in main 'v1.0.0/../x' "$SHA"; do
  tick "$v"
  check "malformed version ignored: $v" "[ ! -f $WORK/curl.log ] && [ ! -f $WORK/deploy.log ]"
done

printf '\n%s passed, %s failed\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ]
