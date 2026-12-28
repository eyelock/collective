#!/usr/bin/env bash
# Tests tools/advisory-merge.sh against a stub gh. Touches no network and no
# repository. Run: tools/advisory-merge_test.sh (needs jq and python3).
# shellcheck disable=SC2016,SC2329  # checks are eval'd later; normal() is called that way
set -euo pipefail

SCRIPT="$(cd "$(dirname "$0")" && pwd)/advisory-merge.sh"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
mkdir "$TMP/bin"

# If anything ever reaches the real gh (a process that outlives this test and its
# stub), it must find no credentials.
export GH_CONFIG_DIR="$TMP/no-gh" GH_TOKEN=stub-only GH_HOST=github.invalid

# The stub keeps each ruleset in $STUB/<id>.json and logs every write to $STUB/puts.
cat >"$TMP/bin/gh" <<'STUB'
#!/usr/bin/env bash
method=GET
[ "$1" = api ] || exit 99
shift
if [ "$1" = -X ]; then method=$2; shift 2; fi
path=${1#repos/eyelock/collective/}
case "$method $path" in
  "GET git/ref/heads/"*) echo '{"object":{"sha":"aaa"}}' ;;
  "GET rules/branches/develop")
    echo '[{"type":"required_status_checks","ruleset_id":1},{"type":"deletion","ruleset_id":3}]' ;;
  "GET rules/branches/hotfix%2Fx")
    echo '[{"type":"required_status_checks","ruleset_id":2},{"type":"deletion","ruleset_id":2}]' ;;
  "GET rulesets/"*) cat "$STUB/${path#rulesets/}.json" ;;
  "PUT rulesets/"*)
    id=${path#rulesets/}
    body=$(cat)
    echo "$id $body" >>"$STUB/puts"
    # FAIL_PUT=<id>:<mode>: refuse to write that bypass mode ("none" is an empty list).
    mode=$(jq -r '.bypass_actors[0].bypass_mode // "none"' <<<"$body")
    [ "${FAIL_PUT:-}" != "$id:$mode" ] || exit 1
    # IGNORE_PUT=<id>:<mode>: report success for that write but change nothing.
    [ "${IGNORE_PUT:-}" != "$id:$mode" ] || exit 0
    jq --argjson b "$body" '. + $b | .updated_at = "later"' "$STUB/$id.json" >"$STUB/$id.new"
    mv "$STUB/$id.new" "$STUB/$id.json" ;;
  "GET compare/"*)
    if [ -f "$STUB/merged" ]; then echo '{"commits":[{"commit":{"message":"Merge commit from fork"}}]}'
    else echo '{"commits":[{"commit":{"message":"an ordinary squash"}}]}'; fi ;;
  *) exit 99 ;;
esac
STUB
chmod +x "$TMP/bin/gh"

# drive SIGNAL_OR_KEYS ARGS...: run the script on a pseudo-terminal, answer the
# question with $ANSWER, then, once it is waiting, send the keys or signal.
cat >"$TMP/drive.py" <<'PY'
import os, pty, signal, sys
action, argv = sys.argv[1], sys.argv[2:]
pid, fd = pty.fork()
if pid == 0:
    # A shell starts background jobs with SIGINT ignored, and a script cannot trap a
    # signal that was ignored when it started: give Ctrl-C its normal meaning back.
    signal.signal(signal.SIGINT, signal.SIG_DFL)
    os.execvp(argv[0], argv)
def hung(*_):
    os.killpg(pid, signal.SIGKILL)
    sys.stdout.write("HUNG: killed after 40s\n" + out.decode(errors="replace")[-1500:])
    sys.exit(99)
out, asked, acted = b"", False, False
signal.signal(signal.SIGALRM, hung)
signal.alarm(40)
while True:
    try:
        chunk = os.read(fd, 1024)
    except OSError:
        break
    if not chunk:
        break
    out += chunk
    if not asked and b"to go ahead: " in out:
        asked = True
        os.write(fd, (os.environ.get("ANSWER", "loosen") + "\n").encode())
    if not acted and b"restore now." in out:
        acted = True
        if action == "enter":
            os.write(fd, b"\n")
        elif action == "merge":
            open(os.path.join(os.environ["STUB"], "merged"), "w").close()
        elif action == "ctrl-c":
            os.write(fd, b"\x03")
        elif action == "term":
            os.kill(pid, signal.SIGTERM)
_, status = os.waitpid(pid, 0)
sys.stdout.write(out.decode(errors="replace").replace("\r", ""))
sys.exit(os.waitstatus_to_exitcode(status) if os.WIFEXITED(status) else 128 + os.WTERMSIG(status))
PY

fails=0
fresh() {
  export STUB="$TMP/$1" ADVISORY_MERGE_STATE_DIR="$TMP/$1/state" ADVISORY_MERGE_POLL_SECS=1
  mkdir -p "$STUB"; : >"$STUB/puts"
  echo '{"id":1,"name":"Develop","rules":[],"updated_at":"then","bypass_actors":[{"actor_id":5,"actor_type":"RepositoryRole","bypass_mode":"pull_request"}]}' >"$STUB/1.json"
  echo '{"id":2,"name":"Hotfix","rules":[],"updated_at":"then","bypass_actors":[]}' >"$STUB/2.json"
}
run() { # ACTION ARGS...
  local action=$1; shift
  set +e
  OUT=$(PATH="$TMP/bin:$PATH" python3 -I "$TMP/drive.py" "$action" "$SCRIPT" "$@" 2>&1)
  STATUS=$?
  set -e
}
check() { # NAME TEST...
  local name=$1; shift
  if "$@"; then echo "ok   $name"; else echo "FAIL $name"; echo "     ${OUT//$'\n'/$'\n'     }"; fails=1; fi
}
bypass() { jq -c '[.bypass_actors[].bypass_mode]' "$STUB/$1.json"; }
normal() { [ "$(bypass 1)" = '["pull_request"]' ] && [ "$(bypass 2)" = '[]' ]; }
puts() { wc -l <"$STUB/puts" | tr -d ' '; }

fresh dry; run none --dry-run develop hotfix/x
check "dry run changes nothing" test "$STATUS/$(puts)" = 0/0
check "dry run picks only the blocking rulesets" test "$(grep -c '^Ruleset ' <<<"$OUT")" = 2

fresh notty
set +e; OUT=$(PATH="$TMP/bin:$PATH" "$SCRIPT" develop </dev/null 2>&1); STATUS=$?; set -e
check "no terminal: refuses, changes nothing" test "$STATUS/$(puts)" = 1/0

fresh no; ANSWER=yes run none develop
check "any other answer: changes nothing" test "$STATUS/$(puts)" = 1/0

fresh merged; run merge develop hotfix/x
check "merge seen: exit 0" test "$STATUS" = 0
check "merge seen: loosened both, restored both" test "$(puts)" = 4
check "merge seen: normal again" normal

fresh enter; run enter develop
check "Enter: exit 2 and normal" eval '[ "$STATUS" = 2 ] && normal'

fresh timeout; run none --timeout 0 develop
check "timeout: exit 2 and normal" eval '[ "$STATUS" = 2 ] && normal'

fresh int; run ctrl-c develop
check "Ctrl-C: exit 130 and normal" eval '[ "$STATUS" = 130 ] && normal'

fresh term; run term develop hotfix/x
check "SIGTERM: exit 143 and normal" eval '[ "$STATUS" = 143 ] && normal'

fresh half; FAIL_PUT=2:always run none develop hotfix/x
check "second loosening fails: exit 1 and normal" eval '[ "$STATUS" = 1 ] && normal'

fresh stuck; FAIL_PUT=1:pull_request run enter develop hotfix/x
check "failed restore: exit 1 and says so" eval '[ "$STATUS" = 1 ] && grep -q "NOT RESTORED: ruleset 1" <<<"$OUT"'
check "failed restore: still restores the other" test "$(bypass 2)" = '[]'
run none --restore "$STUB/state"
check "--restore puts it back" eval '[ "$STATUS" = 0 ] && normal'

fresh ignored; IGNORE_PUT=1:pull_request run enter develop
check "restore accepted but not applied: exit 1 and says so" \
  eval '[ "$STATUS" = 1 ] && grep -q "NOT RESTORED: ruleset 1" <<<"$OUT"'

for bad in abc 1.5 -1 ""; do
  fresh "timeout-$bad"; run none --timeout "$bad" develop
  check "--timeout '$bad': refused, changes nothing" eval '[ "$STATUS" = 1 ] && [ "$(puts)" = 0 ]'
done

fresh zeros; run enter --timeout 08 develop
check "--timeout 08: minutes, not octal" eval '[ "$STATUS" = 2 ] && grep -q "up to 8 minutes" <<<"$OUT" && normal'

fresh left
jq '.bypass_actors[0].bypass_mode = "always"' "$STUB/1.json" >"$STUB/x" && mv "$STUB/x" "$STUB/1.json"
run none develop
check "already loose: refuses, changes nothing" test "$STATUS/$(puts)" = 1/0

exit "$fails"
