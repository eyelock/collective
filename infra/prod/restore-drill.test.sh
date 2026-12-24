#!/usr/bin/env bash
# restore-drill.test.sh — proves restore-drill.sh hands over to the three-layer
# drill (two-channel-drill.sh) by default and keeps the single-stack drill
# behind --legacy-single-stack only (#604), and that a failed local start says why
# (#36). No docker, no AWS: stubs stand in for two-channel-drill.sh and docker,
# and the legacy path is stopped at its first step.
set -uo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
T="$(mktemp -d)"; trap 'rm -rf "$T"' EXIT
cp "$HERE/restore-drill.sh" "$T/"
printf '#!/usr/bin/env bash\necho "TWO-CHANNEL args=[$*] FROM_TREE=${FROM_TREE:-unset}"\n' > "$T/two-channel-drill.sh"
chmod +x "$T/"*.sh
fails=0
ck() { if [ "$2" = "$3" ]; then echo "ok   $1"; else echo "FAIL $1: want [$2] got [$3]"; fails=$((fails+1)); fi; }

ck "default hands over, args pass through" \
  "TWO-CHANNEL args=[--local --negative] FROM_TREE=unset" \
  "$(env -u FROM_TREE "$T/restore-drill.sh" --local --negative)"
ck "tag + --keep pass through" \
  "TWO-CHANNEL args=[v0.7.0 --keep] FROM_TREE=unset" \
  "$(env -u FROM_TREE "$T/restore-drill.sh" v0.7.0 --keep)"
ck "--from-tree maps to FROM_TREE=1" \
  "TWO-CHANNEL args=[--local] FROM_TREE=1" \
  "$(env -u FROM_TREE "$T/restore-drill.sh" --from-tree --local)"
# Legacy: must NOT call the stub; with no aws/ssh it dies early, which is fine.
out="$(env -u FROM_TREE PATH="$T/nobin:/usr/bin:/bin" "$T/restore-drill.sh" --legacy-single-stack --help 2>&1)"
case "$out" in *TWO-CHANNEL*) ck "legacy does not hand over" no yes ;; *) ck "legacy does not hand over" no no ;; esac
case "$out" in *"Collective — the DR restore drill"*) ck "legacy --help shows the old drill" ok ok ;; *) ck "legacy --help shows the old drill" ok "$out" ;; esac
# Box mode with no LOGIN_USER_PROD must fail before provisioning anything (the
# demo-user default must not leak in from local mode). aws/terraform/ssh are
# stubs that record a call, so any provisioning shows up as a marker file.
cp "$HERE/two-channel-drill.sh" "$T/real-two-channel-drill.sh"; chmod +x "$T/real-two-channel-drill.sh"
mkdir -p "$T/stubs"
for c in aws terraform ssh scp; do printf '#!/bin/sh\ntouch "%s/called-%s"\nexit 1\n' "$T" "$c" > "$T/stubs/$c"; chmod +x "$T/stubs/$c"; done
out="$(env -u LOGIN_USER_PROD -u DEPLOY_HOST PATH="$T/stubs:$PATH" RECEIPT="$T/r.md" "$T/real-two-channel-drill.sh" v0.0.0 2>&1)"; rc=$?
ck "box mode without LOGIN_USER_PROD exits non-zero" 1 "$rc"
case "$out" in *"LOGIN_USER_PROD must name a REAL"*) ck "box mode dies with the login message" ok ok ;; *) ck "box mode dies with the login message" ok "$out" ;; esac
calls="$(ls "$T" | grep '^called-' | tr '\n' ' ')"
ck "box mode provisioned nothing" "" "$calls"
# Local mode with a failed start (#36): compose's own error is printed, the
# summary counts the failure and names no receipt. docker is a stub; the copied
# tree keeps the generated dev key out of the checkout.
mkdir -p "$T/tree/infra" "$T/docker-stub"; cp -R "$HERE" "$T/tree/infra/prod"
cat > "$T/docker-stub/docker" <<'STUB'
#!/bin/sh
case "$*" in
  compose*" up -d"*) [ "$STUB_UP" = fail ] && { echo "stub: bind: address already in use" >&2; exit 1; } ;;
  "inspect "*) echo unhealthy ;;
  "logs "*) echo "stub: container log line" ;;
esac
exit 0
STUB
chmod +x "$T/docker-stub/docker"
has() { case "$out" in *"$2"*) ck "$1" ok ok ;; *) ck "$1" ok "$out" ;; esac; }
for mode in fail unhealthy; do
  echo "an earlier run's receipt" > "$T/old.md"
  out="$(env -u DEPLOY_HOST STUB_UP="$mode" PATH="$T/docker-stub:$PATH" RECEIPT="$T/old.md" "$T/tree/infra/prod/two-channel-drill.sh" --local 2>&1)"; rc=$?
  ck "$mode start exits non-zero" 1 "$rc"
  has "$mode start counts the failure" "1 check(s) failed"
  has "$mode start names no earlier receipt" "no receipt written"
  if [ "$mode" = fail ]; then has "failed up prints compose's error" "bind: address already in use"
  else has "unhealthy container prints its log" "stub: container log line"; fi
done
[ "$fails" = 0 ] && echo "ALL PASSED" || { echo "$fails FAILED"; exit 1; }
