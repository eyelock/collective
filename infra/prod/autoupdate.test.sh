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
  *ALERT_TOPIC_ARN*) [ "${STUB_TOPIC_RC:-0}" = 0 ] && printf 'arn:topic' ;;
  # sns.log holds every attempt, sent or not.
  "sns publish"*) echo "$*" >>"$STUB_DIR/sns.log"; exit "${STUB_PUBLISH_RC:-0}" ;;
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
cat >"$BIN/df" <<'STUB'
#!/usr/bin/env bash
case "${!#}" in
  /) pct="${STUB_ROOT_PCT:-10}" ;;
  */data) pct="${STUB_DATA_PCT:-10}" ;;
  *) exit 1 ;;
esac
printf 'Use%%\n%s%%\n' "$pct"
STUB
# STUB_DATA_MOUNTED=1: the box has a data volume.
cat >"$BIN/mountpoint" <<'STUB'
#!/usr/bin/env bash
[ "${STUB_DATA_MOUNTED:-0}" = 1 ]
STUB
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
    COLLECTIVE_DISKWATCH_STATE_DIR="$WORK/run" COLLECTIVE_DATA_MOUNT="$WORK/data" \
    "$HERE/autoupdate.sh" >/dev/null 2>&1 || true
}
mkdir -p "$WORK/run"
# watch — one tick for the disk watch alone; pages and state carry over.
watch() { rm -f "${WORK:?}/sns.log"; tick ""; }
pages()  { if [ -f "$WORK/sns.log" ]; then grep -c . "$WORK/sns.log"; else echo 0; fi; }
paged()  { grep -q -- "$1" "$WORK/sns.log" 2>/dev/null; }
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

# disk watch, box with no data volume
STUB_ROOT_PCT=10 STUB_DATA_PCT=95 watch
check "no data volume: only / is watched"   "[ \$(pages) = 0 ]"
STUB_ROOT_PCT=85 STUB_DATA_PCT=95 watch
check "no data volume: root disk pages once" "[ \$(pages) = 1 ] && paged 'root disk at 85%'"
STUB_ROOT_PCT=85 watch
check "no data volume: debounced"           "[ \$(pages) = 0 ]"
STUB_ROOT_PCT=10 watch

# disk watch, box with a data volume
export STUB_DATA_MOUNTED=1
STUB_DATA_PCT=80 watch
check "data volume pages at the threshold"  "[ \$(pages) = 1 ] && paged 'data volume .*at 80%' && ! paged 'root disk'"
STUB_DATA_PCT=90 watch
check "data volume: debounced"              "[ \$(pages) = 0 ]"
STUB_ROOT_PCT=85 STUB_DATA_PCT=90 watch
check "root still pages while data is full" "[ \$(pages) = 1 ] && paged 'root disk at 85%'"
STUB_ROOT_PCT=85 STUB_DATA_PCT=10 watch
check "data recovery sends nothing"         "[ \$(pages) = 0 ]"
STUB_ROOT_PCT=85 STUB_DATA_PCT=81 watch
check "data volume re-arms on its own"      "[ \$(pages) = 1 ] && paged 'data volume .*at 81%'"
STUB_DATA_PCT=10 watch
STUB_ROOT_PCT=91 STUB_DATA_PCT=92 watch
check "both full: one page each"            "[ \$(pages) = 2 ] && paged 'root disk at 91%' && paged 'data volume .*at 92%'"

# disk watch, a page that does not get out (#200)
STUB_ROOT_PCT=10 STUB_DATA_PCT=10 watch
STUB_PUBLISH_RC=1 STUB_ROOT_PCT=85 watch
check "failed send is logged"               "[ \$(pages) = 1 ] && grep -q 'not sent for root disk' $WORK/auto.log"
STUB_PUBLISH_RC=1 STUB_ROOT_PCT=85 watch
check "failed send is tried again"          "[ \$(pages) = 1 ]"
STUB_ROOT_PCT=85 watch
check "retry sends the page"                "[ \$(pages) = 1 ] && paged 'root disk at 85%'"
STUB_ROOT_PCT=85 watch
check "debounced once sent"                 "[ \$(pages) = 0 ]"
STUB_ROOT_PCT=10 watch
STUB_TOPIC_RC=1 STUB_ROOT_PCT=85 watch
check "unreadable topic: nothing sent"      "[ \$(pages) = 0 ] && grep -q 'not sent for root disk' $WORK/auto.log"
STUB_ROOT_PCT=85 watch
check "unreadable topic: tried again"       "[ \$(pages) = 1 ]"
STUB_ROOT_PCT=10 watch
STUB_PUBLISH_RC=1 STUB_DATA_PCT=90 watch
STUB_DATA_PCT=90 watch
check "data volume: failed send is retried" "[ \$(pages) = 1 ] && paged 'data volume .*at 90%'"
unset STUB_DATA_MOUNTED

printf '\n%s passed, %s failed\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ]
