#!/usr/bin/env bash
# Shared helpers for Collective E2E test scripts.
#
# Each test script `source`s this file and uses:
#   step <T-id> <human description>      — declare a test step
#   pass                                 — record success for the current step
#   fail <reason>                        — record failure for the current step
#   assert_eq <expected> <actual>        — convenience: pass/fail by string equality
#   assert_nonempty <value>              — convenience: pass if value is non-empty
#   acquire_token <user> [password]      — Keycloak password grant
#   decode_jwt <token>                   — decode the payload to JSON
#   jpath <json> <key chain>             — extract a JSON value (e.g. "['a']['b']")
#   jpython <json> <python expression>   — evaluate any python expression on `d`
#   psql_exec [psql flags…]              — run psql against the dockerized DB
#   psql_count <table>                   — bare integer count of rows in <table>
#   prove_handle <user> <adapter> <address> [integration-id]
#                                        — give a c0 member a proven handle
#   http_status <curl args…>             — echo just the HTTP status code
#   serve_git <project-root>             — serve fixture repos over HTTP
#   print_summary                        — exit code 0 iff every step passed,
#                                          and write a JSON summary to
#                                          tests/e2e/.runs/<script>.json
#
# Environment overrides (all defaulted for local dev):
#   KEYCLOAK_URL  REALM  CLIENT_ID
#   GATEWAY_URL  REGISTRY_URL  CONCIERGE_URL  METER_URL  NOTIFIER_URL
#   POSTGRES_SERVICE

: "${KEYCLOAK_URL:=http://localhost:8080}"
: "${REALM:=c0}"
: "${CLIENT_ID:=collective-platform}"
: "${GATEWAY_URL:=http://localhost:7100}"
: "${REGISTRY_URL:=http://localhost:7101}"
: "${CONCIERGE_URL:=http://localhost:7200}"
: "${METER_URL:=http://localhost:7300}"
: "${NOTIFIER_URL:=http://localhost:7400}"
: "${POSTGRES_SERVICE:=postgres}"

# Counters and identity
: "${PASS:=0}"
: "${FAIL:=0}"
: "${SKIP:=0}"
FAILED_IDS=()
CURRENT_TEST_ID=""
CURRENT_DESC=""

# Per-script identity for the JSON summary.
# BASH_SOURCE[1] is the file that `source`d this lib — the actual test script.
_LIB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
RUNS_DIR="${RUNS_DIR:-$_LIB_DIR/.runs}"
SCRIPT_BASENAME="$(basename "${BASH_SOURCE[1]:-unknown.sh}")"
SCRIPT_NAME="${SCRIPT_BASENAME%.sh}"
SCRIPT_JSON="$RUNS_DIR/$SCRIPT_NAME.json"
START_EPOCH=$(date +%s)

step() {
  CURRENT_TEST_ID="$1"
  CURRENT_DESC="$2"
}

pass() {
  echo "  ✓ ${CURRENT_TEST_ID}  ${CURRENT_DESC}"
  PASS=$((PASS + 1))
}

fail() {
  echo "  ✗ ${CURRENT_TEST_ID}  ${CURRENT_DESC}"
  [ -n "${1:-}" ] && echo "      ${1}"
  FAIL=$((FAIL + 1))
  FAILED_IDS+=("${CURRENT_TEST_ID}")
}

skip() {
  echo "  - ${CURRENT_TEST_ID}  ${CURRENT_DESC} (skipped: ${1:-})"
  SKIP=$((SKIP + 1))
}

# serve_git <project-root> serves the repositories under it over smart HTTP on
# loopback, setting GIT_HTTP_URL and GIT_HTTP_PID (the caller kills it). Skill
# import refuses file://, and the registry must list 127.0.0.1 in
# OUTBOUND_ALLOWED_HOSTS to reach this.
serve_git() {
  local port_file="$1/.git-http-port"
  rm -f "$port_file"
  python3 "$_LIB_DIR/git-http-server.py" "$1" "$port_file" >/dev/null 2>&1 &
  GIT_HTTP_PID=$!
  for _ in $(seq 1 50); do [ -s "$port_file" ] && break; sleep 0.1; done
  GIT_HTTP_URL="http://127.0.0.1:$(cat "$port_file" 2>/dev/null)"
}

assert_eq() {
  local expected="$1" actual="$2"
  if [ "$expected" = "$actual" ]; then
    pass
  else
    fail "expected: '$expected'   actual: '$actual'"
  fi
}

assert_nonempty() {
  if [ -n "${1:-}" ]; then
    pass
  else
    fail "expected non-empty value"
  fi
}

# Keycloak password grant. Echoes access_token (empty string on failure).
acquire_token() {
  local user="$1" password="${2:-dev}"
  curl -s -X POST "$KEYCLOAK_URL/realms/$REALM/protocol/openid-connect/token" \
    -H "Content-Type: application/x-www-form-urlencoded" \
    -d "grant_type=password&client_id=$CLIENT_ID&username=$user&password=$password" \
    | python3 -c "import json,sys
try:
  d = json.load(sys.stdin)
  print(d.get('access_token',''))
except Exception:
  print('')"
}

# Resolve a partner-owned agent's id by NAME from its owner's workspace
# listing. ADR-0095: the demo joke/secret rows (fixed UUIDs …0001/0002) are
# collective TEMPLATES now; every partner holds their own copy with a fresh
# UUID, so owner-semantics steps resolve the copy at run time.
# Usage: agent_id_by_name <owner-token> <workspace-slug> <agent-name>
agent_id_by_name() {
  local token="$1" ws="$2" name="$3"
  curl -s -H "Authorization: Bearer $token" \
    "$REGISTRY_URL/v1/workspaces/$ws/agents?collective_id=c0" \
    | python3 -c "import json,sys
try:
  d = json.load(sys.stdin)
  print(next((a['agent_id'] for a in d.get('agents',[]) if a.get('name')=='$name'), ''))
except Exception:
  print('')"
}

# --- onboarding helpers (ADR-0121) -----------------------------------------
# Activation now creates a REAL Keycloak login (username + password) instead of a
# member-session token, for both lanes. These helpers encapsulate the new flow so
# the membership chapters stay readable.

# Master-admin token for cleaning up Keycloak users created during a test.
kc_admin_token() {
  curl -s -X POST "$KEYCLOAK_URL/realms/master/protocol/openid-connect/token" \
    -d "grant_type=password&client_id=admin-cli&username=${KEYCLOAK_ADMIN:-admin}&password=${KEYCLOAK_ADMIN_PASSWORD:-admin}" \
    | python3 -c "import json,sys; print(json.load(sys.stdin).get('access_token',''))"
}

# Delete a Keycloak user by username in <realm> (idempotent) — test cleanup so a
# username/email is free on re-run.
kc_delete_user() {
  local realm="$1" user="$2" atok kcid
  atok=$(kc_admin_token)
  [ -z "$atok" ] && return 0
  kcid=$(curl -s "$KEYCLOAK_URL/admin/realms/$realm/users?username=$user" -H "Authorization: Bearer $atok" \
    | python3 -c "import json,sys; d=json.load(sys.stdin); print(d[0]['id'] if d else '')")
  [ -n "$kcid" ] && curl -s -o /dev/null -X DELETE "$KEYCLOAK_URL/admin/realms/$realm/users/$kcid" -H "Authorization: Bearer $atok"
  return 0
}

# Bring a contractor card on board and activate it as a real-login Associate
# (ADR-0121). Creates a card WITH a contact email, strikes the invite, activates
# with a password, and returns a Keycloak login token for the new member. Sets
# globals OB_CARD_ID and OB_RAW_TOKEN for chapters that assert on them.
# Usage: tok=$(onboard_associate <owner-token> <owner-ws> <card-name> <username> <password>)
onboard_associate() {
  local otok="$1" ws="$2" cardname="$3" user="$4" pass="$5"
  OB_CARD_ID=$(jpath "$(curl -s -X POST -H "Authorization: Bearer $otok" -H 'Content-Type: application/json' \
    -d "{\"name\":\"$cardname\",\"contact\":\"$user@e2e.example.com\",\"skills\":[\"e2e\"],\"availability\":\"available\"}" \
    "$REGISTRY_URL/v1/workspaces/$ws/cards")" "['card_id']")
  OB_RAW_TOKEN=$(jpath "$(curl -s -X POST -H "Authorization: Bearer $otok" -H 'Content-Type: application/json' \
    -d "{\"card_id\":\"$OB_CARD_ID\"}" "$REGISTRY_URL/v1/workspaces/$ws/invitations")" "['token']")
  curl -s -o /dev/null --max-time 10 -X POST -H 'Content-Type: application/json' \
    -d "{\"token\":\"$OB_RAW_TOKEN\",\"username\":\"$user\",\"display_name\":\"$user\",\"password\":\"$pass\"}" \
    "$GATEWAY_URL/v1/invitations/accept"
  acquire_token "$user" "$pass"
}

# Decode JWT payload to JSON.
decode_jwt() {
  local token="$1"
  python3 - <<PY
import base64, json
tok = "$token"
parts = tok.split('.')
if len(parts) != 3:
    raise SystemExit("malformed token")
payload = parts[1] + '=' * (4 - len(parts[1]) % 4)
print(json.dumps(json.loads(base64.urlsafe_b64decode(payload))))
PY
}

# Extract a value from JSON via a key-chain on the loaded JSON.
# Example: jpath "$resp" "['results'][0]['name']"
jpath() {
  local json="$1" expr="$2"
  echo "$json" | python3 -c "import json,sys; d=json.load(sys.stdin); print(d$expr)"
}

# Evaluate an arbitrary Python expression with the loaded JSON bound to `d`.
# Example: jpython "$resp" "len(d['results'])"
jpython() {
  local json="$1" expr="$2"
  echo "$json" | python3 -c "import json,sys; d=json.load(sys.stdin); print($expr)"
}

# Re-run a command until its stdout equals <expected> or <timeout_s> elapses.
# Echoes the last stdout seen (so the caller can assert on it and surface the
# real mismatch); returns 0 on match, 1 on timeout.
#
# Use this instead of a fixed `sleep` whenever reading state produced by an
# async pipeline (e.g. the notifier projection: gateway → logger → notifier,
# two 500ms hops that can exceed 2s under CI load).
#   poll_until 10 "True" notif_present "$TOK" "$URL" "$SID" question_received
poll_until() {
  local timeout="$1" expected="$2"; shift 2
  local deadline=$(( $(date +%s) + timeout )) actual=""
  while [ "$(date +%s)" -lt "$deadline" ]; do
    actual="$("$@" 2>/dev/null)"
    if [ "$actual" = "$expected" ]; then
      printf '%s' "$actual"
      return 0
    fi
    sleep 0.5
  done
  printf '%s' "$actual"
  return 1
}

# Print "True"/"False": does <url> contain a notification matching both
# <subject_id> and <notification_type>? Designed as a `poll_until` predicate.
#   notif_present <token> <url> <subject_id> <notification_type>
notif_present() {
  local token="$1" url="$2" sid="$3" ntype="$4"
  curl -s -H "Authorization: Bearer $token" "$url" \
    | python3 -c "import json,sys
d=json.load(sys.stdin)
print(any(n['notification_type']=='$ntype' and n.get('subject_id')=='$sid' for n in d))"
}

# Print <field> of the first notification in <notifications_json> matching both
# <subject_id> and <notification_type> (empty string if none match). Selecting
# by subject_id avoids trusting notifications[0], which can be a stale row from
# an earlier step when projection lags — the notifications table accumulates
# across the suite.
#   select_notif_field <notifications_json> <subject_id> <notification_type> <field>
select_notif_field() {
  jpython "$1" \
    "next((n.get('$4','') for n in d if n.get('subject_id')=='$2' and n['notification_type']=='$3'), '')"
}

# Run psql against the dockerized Postgres (tuples-only, unaligned).
psql_exec() {
  docker compose exec -T "$POSTGRES_SERVICE" psql -U collective -d collective -tA "$@"
}

# Bare integer count of rows in a table (or table expression).
psql_count() {
  psql_exec -c "SELECT count(*) FROM $1;" | tr -d ' '
}

# An eval run does not start without a model key (ADR-0156 §4). On a stack with
# no ANTHROPIC_API_KEY this stores a throwaway collective key, so a chapter's
# runs start and their model calls fail honestly. With a real key it does
# nothing. Call eval_dummy_key_drop on exit.
eval_dummy_key() { # <collective admin token>
  eval_dummy_key_drop
  [ -n "${ANTHROPIC_API_KEY:-}" ] && return 0
  curl -s -o /dev/null -X POST "$GATEWAY_URL/v1/integrations" \
    -H "Authorization: Bearer $1" -H "Content-Type: application/json" \
    -d '{"owner_scope":"collective","kind":"anthropic","display_name":"e2e-eval-dummy-key","credentials":{"api_key":"sk-ant-e2e-fake"}}'
}

# The body of a skill run a member starts: the tier and the code of the estimate
# they saw (ADR-0156 §4). The gateway refuses a run without one. The code is
# empty when there is no estimate, and the run then answers with why.
run_body() { # <token> <skill_id> <bronze|silver>
  local code
  code=$(curl -s "$GATEWAY_URL/v1/skills/$2/evals/estimate?tier=$3" -H "Authorization: Bearer $1" |
    python3 -c 'import json,sys; print(json.load(sys.stdin).get("estimate_code",""))' 2>/dev/null)
  printf '{"tier":"%s","estimate_code":"%s"}' "$3" "$code"
}

eval_dummy_key_drop() {
  psql_exec -c "DELETE FROM integrations WHERE display_name='e2e-eval-dummy-key';" >/dev/null 2>&1 || true
}

# Gives a c0 member a proven handle, as proving it through the product would, by
# inserting the row. Messages and mail are credited by these rows, not by a link
# alone. An email proof with no integration id gets a stand-in for the sender
# that would have carried its code. Re-running replaces the earlier row.
prove_handle() {
  local user="$1" adapter="$2" address="$3" integration="${4:-}"
  local earlier="adapter='$adapter' AND lower(address)=lower('$address')"
  [ -n "$integration" ] && earlier="$earlier AND integration_id='$integration'"
  psql_exec -q -v ON_ERROR_STOP=1 -c "DELETE FROM external_identities WHERE $earlier;
    INSERT INTO external_identities (collective_id, partner_id, adapter, address, integration_id, proven_at)
    SELECT p.collective_id, p.id, '$adapter', '$address', COALESCE(NULLIF('$integration','')::uuid, gen_random_uuid()), now()
    FROM partners p JOIN collectives c ON c.id = p.collective_id
    WHERE c.slug = 'c0' AND p.username = '$user';" >/dev/null ||
    echo "prove_handle: could not prove $adapter $address for $user" >&2
}

# HTTP helper: echo the status code only.
http_status() {
  curl -s -o /dev/null -w "%{http_code}" "$@"
}

# Ensure the starter fixture agents exist (ADR-0134:
# pick-me-some-music, say-it-better, …). They're seeded by
# tools/provision-partner seed-fixtures (idempotent, direct-to-DB), NOT by
# migrations — so a fresh CI database doesn't have them. Chapters that
# exercise them (21's discover-quality cases, 50's collective:full
# reachability guard) call this before their steps. The dev all-zeros root
# key matches the registry's dev default (same as make seed-collective-fixtures).
ensure_starter_fixtures() {
  local n
  n=$(psql_exec -c "SELECT count(*) FROM agents WHERE name = 'pick-me-some-music' AND owner_scope = 'collective';" | tr -d ' ')
  [ "${n:-0}" -ge 1 ] && return 0
  local root
  root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
  (cd "$root/tools/provision-partner" &&
    COLLECTIVE_ROOT_KEY="${COLLECTIVE_ROOT_KEY:-0000000000000000000000000000000000000000000000000000000000000000}" \
      go run . seed-fixtures \
      --database-url "${DATABASE_URL:-postgres://collective:dev@localhost:5432/collective?sslmode=disable}" \
      --repo-root "$root") >/dev/null
}

# Write the per-script summary as JSON to tests/e2e/.runs/<script>.json.
# Sensor-friendly: machine-readable, single file per run, easy to poll.
write_json_summary() {
  mkdir -p "$RUNS_DIR"
  local end_epoch
  end_epoch=$(date +%s)
  PASS="$PASS" FAIL="$FAIL" SKIP="$SKIP" \
    SCRIPT_NAME="$SCRIPT_NAME" \
    START="$START_EPOCH" END="$end_epoch" \
    FAILED_IDS="${FAILED_IDS[*]:-}" \
    python3 -c '
import json, os, datetime
ok = int(os.environ["FAIL"]) == 0
ids = [x for x in os.environ.get("FAILED_IDS", "").split() if x]
d = {
  "name": os.environ["SCRIPT_NAME"],
  "started_at": datetime.datetime.fromtimestamp(int(os.environ["START"]), datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
  "ended_at":   datetime.datetime.fromtimestamp(int(os.environ["END"]), datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
  "duration_seconds": int(os.environ["END"]) - int(os.environ["START"]),
  "pass": int(os.environ["PASS"]),
  "fail": int(os.environ["FAIL"]),
  "skip": int(os.environ["SKIP"]),
  "failed_ids": ids,
  "ok": ok,
}
print(json.dumps(d, indent=2))
' > "$SCRIPT_JSON"
}

print_summary() {
  write_json_summary
  echo
  echo "=========================================="
  printf "  Pass:  %d\n" "$PASS"
  printf "  Fail:  %d\n" "$FAIL"
  printf "  Skip:  %d\n" "$SKIP"
  if [ "$FAIL" -gt 0 ]; then
    echo "  Failed IDs: ${FAILED_IDS[*]}"
  fi
  echo "  Summary:  $SCRIPT_JSON"
  echo "=========================================="
  [ "$FAIL" -eq 0 ]
}

# notification_header <address> <subject-id> <header> prints that header of the
# notification GreenMail holds for that address about that subject.
notification_header() {
  python3 - "${SMTP_HOST:-localhost}" "${GREENMAIL_IMAP_PORT:-3143}" "$1" "$2" "$3" <<'PY'
import email, imaplib, sys, time
host, port, address, subject, header = sys.argv[1:]
for _ in range(30):
    m = imaplib.IMAP4(host, int(port))
    m.login(address, 'test')
    m.select('INBOX')
    for num in m.search(None, 'ALL')[1][0].split():
        msg = email.message_from_bytes(m.fetch(num, '(RFC822)')[1][0][1])
        if msg['X-Collective-Subject-ID'] == subject and msg[header]:
            print(msg[header])
            sys.exit(0)
    m.logout()
    time.sleep(1)
sys.exit(1)
PY
}

# reply_token <address> <subject-id> prints the reply token from that
# notification.
reply_token() { notification_header "$1" "$2" X-Collective-Reply-Token; }

# smtp_send <from> <to> sends the message on stdin (CRLF line ends) to GreenMail.
smtp_send() {
  local data line
  data=$(cat)
  exec 3<>"/dev/tcp/${SMTP_HOST:-localhost}/${SMTP_PORT:-1025}"
  read -r _ <&3
  for line in "HELO e2e" "MAIL FROM:<$1>" "RCPT TO:<$2>" "DATA"; do
    printf '%s\r\n' "$line" >&3; read -r _ <&3
  done
  printf '%s\r\n.\r\n' "${data%$'\r'}" >&3
  read -r _ <&3
  printf 'QUIT\r\n' >&3; read -r _ <&3
  exec 3<&- ; exec 3>&-
}

# send_signed_reply <from> <to> <message-id> <subject-id> <token> <body> sends a
# reply signed by the sender's domain, the thread headers included. An empty
# token leaves its header out.
send_signed_reply() {
  local token=""
  [ -z "$5" ] || token="X-Collective-Reply-Token: $5"$'\n'
  printf 'From: %s\nTo: %s\nSubject: re\nMessage-Id: <%s>\nX-Collective-Subject-ID: %s\n%s\n%s\n' \
    "$1" "$2" "$3" "$4" "$token" "$6" |
    "$(dirname "${BASH_SOURCE[0]}")/../../tools/dev/sign-mail.sh" | smtp_send "$1" "$2"
}
