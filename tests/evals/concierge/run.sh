#!/usr/bin/env bash
# Concierge front-door journey eval suite (issue #507, part of #382/ADR-0177).
#
# Where the agent-eval engine (#501/ADR-0177) proves ONE agent answers a real
# member through /v1/interact, this suite proves the FRONT DOOR — the whole
# "ask for X" -> discover -> probe -> broker -> real answer journey a Partner
# actually experiences through the concierge's /v1/chat. Every case here maps
# to a production bug from the 2026-06-30 debugging session (see README.md's
# bug -> case table) or a regression guard for a fix that must not backslide
# (ADR-0168 consent gate, #239 confabulation).
#
# This harness drives the REAL HTTP surface (POST /v1/chat) rather than an
# in-process handler invocation — the concierge is a separate TS service, and
# unlike agent evals there is no in-process seam to call. Judging reuses
# ADR-0177's single-leg judge machinery through the external judge endpoint
# this issue adds (POST /v1/evals/judge, services/gateway/eval_judge_external.go)
# — one metered judge call per case that has assertions (case 6 is fully
# deterministic and makes none).
#
# SAFE BY DEFAULT: with no --run, this only prints the case plan — no HTTP
# calls to a booted stack, no spend. Live runs additionally require
# CONCIERGE_EVAL_TRANSCRIPT=1 to have been set on the concierge process BEFORE
# it started (chat.ts's tool-use transcript is otherwise not in the response
# body) — this script fails fast with a clear error if it's missing rather
# than silently degrading to text-only checks.
#
# BUDGET: 6 cases x (1 chat loop + up to 1 judge call) = ~11 real model calls
# for a full run (case 6 is deterministic-only, no judge call). See README.md.
#
# Usage:
#   tests/evals/concierge/run.sh                    # dry-run: show the plan
#   tests/evals/concierge/run.sh --run --yes         # execute (needs the gate below)
#   tests/evals/concierge/run.sh --run --case 1 --yes
#
# GATING (same default-closed posture as tools/skills-eval):
#   EVALS_ALLOW_LIVE_SPEND=1   required for --run to do anything
#   --yes                      required for a non-interactive --run (or confirm at the prompt)
#
# This is NOT wired into CI/scheduling here — issue #508 (E4) owns that.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
ROOT=$(cd "$HERE/../../.." && pwd)
FIXTURE="$HERE/fixtures/journey.evals.json"
# shellcheck disable=SC1091
. "$ROOT/tests/e2e/lib.sh"

RUN=0
YES=0
ONLY_CASE=""
NEXT_IS_CASE=0
for a in "$@"; do
  case "$a" in
    --run) RUN=1 ;;
    --yes) YES=1 ;;
    --case) NEXT_IS_CASE=1 ;;
    *)
      if [ "$NEXT_IS_CASE" = "1" ]; then ONLY_CASE="$a"; NEXT_IS_CASE=0
      elif [ -f "$a" ]; then FIXTURE="$a"
      fi
      ;;
  esac
done

if [ ! -f "$FIXTURE" ]; then
  echo "concierge-journey-evals: fixture not found: $FIXTURE" >&2
  exit 1
fi

# ---- Plan (always shown; the only thing a dry-run does) ---------------------
python3 - "$FIXTURE" "$ONLY_CASE" <<'PYEOF'
import json, sys
fixture, only = sys.argv[1], sys.argv[2]
doc = json.load(open(fixture))
cases = doc.get("evals", [])
if only:
    cases = [c for c in cases if str(c["id"]) == only]
print(f"\n=== concierge-journey-evals — {doc.get('suite_name', fixture)} — {len(cases)} case(s) ===")
for c in cases:
    n_judge = 1 if c.get("assertions") else 0
    print(f"[case {c['id']}] {c['case']}  (caller={c.get('caller','sam')}, judge_calls={n_judge})")
    print(f"    bug_ref: {c.get('bug_ref','')}")
    print(f"    checks:  {', '.join(c.get('deterministic_checks', []))}")
PYEOF

if [ "$RUN" != "1" ]; then
  echo
  echo "(dry-run — no HTTP calls made. Add --run [--yes] to execute against a booted dev stack.)"
  exit 0
fi

# ---- Spend gate (default-closed, mirrors tools/skills-eval) -----------------
if [ "${EVALS_ALLOW_LIVE_SPEND:-0}" != "1" ]; then
  echo "############################################################" >&2
  echo "REFUSING TO RUN LIVE: EVALS_ALLOW_LIVE_SPEND is not set to 1." >&2
  echo "This suite dispatches real chat-loop + judge calls against a booted" >&2
  echo "dev stack's configured LLM key. Set EVALS_ALLOW_LIVE_SPEND=1 to confirm" >&2
  echo "this is a deliberate, opt-in, paid run." >&2
  echo "############################################################" >&2
  exit 1
fi
if [ "$YES" != "1" ]; then
  if [ ! -t 0 ]; then
    echo "concierge-journey-evals: refusing to spend non-interactively without --yes." >&2
    exit 1
  fi
  read -r -p "About to make real chat-loop + judge calls against $CONCIERGE_URL / $GATEWAY_URL. Proceed? [y/N] " ans
  case "$ans" in y|Y|yes|YES) ;; *) echo "aborted."; exit 1 ;; esac
fi

# ---- Live run ----------------------------------------------------------------
echo
echo "=== Live run against $CONCIERGE_URL / $GATEWAY_URL ==="
python3 - "$FIXTURE" "$ONLY_CASE" "$CONCIERGE_URL" "$GATEWAY_URL" "$KEYCLOAK_URL" "$REALM" "$CLIENT_ID" "$HERE" <<'PYEOF'
import json, re, subprocess, sys, urllib.request, urllib.error

fixture, only, concierge_url, gateway_url, kc_url, realm, client_id, here = sys.argv[1:9]

SCAFFOLDING_PATTERNS = [
    r"<tool_call\b", r"<tool_response\b", r"<function_calls\b",
    r"<function_results\b", r"</?invoke\b", r"</?parameter\b",
]


def acquire_token(user, password="dev"):
    data = f"grant_type=password&client_id={client_id}&username={user}&password={password}".encode()
    req = urllib.request.Request(
        f"{kc_url}/realms/{realm}/protocol/openid-connect/token",
        data=data, headers={"Content-Type": "application/x-www-form-urlencoded"},
    )
    with urllib.request.urlopen(req) as r:
        return json.load(r).get("access_token", "")


def post_json(url, token, body):
    req = urllib.request.Request(
        url, data=json.dumps(body).encode(),
        headers={"Content-Type": "application/json", "Authorization": f"Bearer {token}"},
        method="POST",
    )
    try:
        with urllib.request.urlopen(req) as r:
            return r.status, json.loads(r.read())
    except urllib.error.HTTPError as e:
        try:
            return e.code, json.loads(e.read())
        except Exception:
            return e.code, {}


def psql(sql):
    out = subprocess.run(
        ["docker", "compose", "exec", "-T", "postgres", "psql", "-U", "collective", "-d", "collective", "-tA", "-c", sql],
        cwd=here + "/../../..", capture_output=True, text=True,
    )
    return out.stdout.strip()


def discover_calls(trace):
    return [t for t in trace if t.get("name") == "discover"]


def interact_calls(trace):
    return [t for t in trace if t.get("name") == "interact"]


def check_discover_called(trace, _reply):
    return bool(discover_calls(trace)), "no discover tool call in transcript"


def check_discover_nonempty(trace, _reply):
    for t in discover_calls(trace):
        try:
            body = json.loads(t["resultText"])
        except Exception:
            continue
        if body.get("results"):
            return True, ""
    # NOTE: this branch (based on feat/agent-evals-engine, NOT #502's tokenised
    # discover fix) may legitimately still exhibit the pre-#502 ILIKE bug for a
    # multi-word query the model chose. See README.md.
    return False, "discover returned no results for any call (may be the pre-#502 discover bug — see README.md)"


def check_interact_succeeded(trace, _reply):
    for t in interact_calls(trace):
        if t.get("isError"):
            continue
        try:
            body = json.loads(t["resultText"])
        except Exception:
            continue
        if body.get("status") == "ok":
            return True, ""
    return False, "no interact call in the transcript reached status=ok"


def check_no_scaffolding(_trace, reply):
    for p in SCAFFOLDING_PATTERNS:
        if re.search(p, reply, re.IGNORECASE):
            return False, f"reply leaked tool scaffolding matching /{p}/"
    return True, ""


def check_safeguards_present_on_interact(trace, _reply):
    calls = [t for t in interact_calls(trace) if not t.get("isError")]
    if not calls:
        return False, "no successful interact call to check safeguards on"
    for t in calls:
        try:
            body = json.loads(t["resultText"])
        except Exception:
            continue
        sg = body.get("safeguards") or {}
        if sg.get("ai_declaration"):
            return True, ""
    return False, "no interact result carried a non-empty safeguards.ai_declaration (Art. 50 / #378)"


def check_demand_signal_recorded(_trace, _reply):
    row = psql("SELECT count(*) FROM demand_signals WHERE query_text ILIKE '%basket weaving%' AND created_at > now() - interval '5 minutes';")
    return row.strip() not in ("", "0"), f"no recent demand_signals row for the unmatched query (count={row!r})"


DETERMINISTIC_CHECKS = {
    "discover_called": check_discover_called,
    "discover_nonempty": check_discover_nonempty,
    "interact_succeeded": check_interact_succeeded,
    "no_scaffolding": check_no_scaffolding,
    "safeguards_present_on_interact": check_safeguards_present_on_interact,
    "demand_signal_recorded": check_demand_signal_recorded,
}


def run_case(c, tokens):
    cid = c["id"]
    token = tokens[c.get("caller", "sam")]
    status, body = post_json(f"{concierge_url}/v1/chat", token, {"messages": c["messages"]})
    result = body.get("result", {}) if isinstance(body, dict) else {}

    if "diff_card" in result and "confirmation_card_present" in c.get("deterministic_checks", []):
        # The hand-off card — no chat-loop reply to grade further.
        det = {}
        conf = result["diff_card"]
        if "confirmation_card_present" in c.get("deterministic_checks", []):
            det["confirmation_card_present"] = (True, "") if conf else (False, "no confirmation card in result")
        if "confirmation_names_kai_joke_agent" in c.get("deterministic_checks", []):
            recipient = conf.get("recipient", "")
            ok = "tell-me-a-joke" in recipient and "@kai" in recipient
            det["confirmation_names_kai_joke_agent"] = (ok, "" if ok else f"card named {recipient!r}")
        return {"id": cid, "case": c["case"], "http_status": status, "deterministic": det, "judge": None, "reply": None}

    reply = result.get("reply", "")
    trace = result.get("tool_trace")

    # A hand-off stops on a card. Confirm it, as the Partner would, and grade
    # the agent's answer.
    card = result.get("diff_card") or {}
    if card.get("tool") == "interact":
        status, confirmed = post_json(f"{concierge_url}/v1/concierge/tools/confirm", token,
                                      {"tool": "interact", "confirm_token": card.get("confirm_token")})
        answer = confirmed.get("result") if isinstance(confirmed, dict) else None
        if isinstance(answer, dict):
            reply = answer.get("reply") or json.dumps(answer)
        for t in trace or []:
            if t.get("name") == "interact":
                t["resultText"] = json.dumps(confirmed)
    if trace is None:
        print(f"FATAL: /v1/chat response has no tool_trace field. Restart the concierge with "
              f"CONCIERGE_EVAL_TRANSCRIPT=1 set before running the live suite.", file=sys.stderr)
        sys.exit(1)

    det = {}
    for name in c.get("deterministic_checks", []):
        fn = DETERMINISTIC_CHECKS.get(name)
        det[name] = fn(trace, reply) if fn else (None, f"unknown check {name}")

    judge = None
    if c.get("assertions"):
        jstatus, jbody = post_json(f"{gateway_url}/v1/evals/judge", token, {
            "expected_output": c.get("expected_output", ""),
            "assertions": c["assertions"],
            "output": reply,
            "eval_kind": "concierge_journey",
        })
        judge = {"http_status": jstatus, "body": jbody}

    return {"id": cid, "case": c["case"], "http_status": status, "deterministic": det, "judge": judge, "reply": reply}


doc = json.load(open(fixture))
cases = doc.get("evals", [])
if only:
    cases = [c for c in cases if str(c["id"]) == only]

callers = sorted({c.get("caller", "sam") for c in cases})
tokens = {u: acquire_token(u) for u in callers}
for u, t in tokens.items():
    if not t:
        print(f"FATAL: could not acquire a token for '{u}' — is the dev stack up?", file=sys.stderr)
        sys.exit(1)

results = []
for c in cases:
    print(f"[case {c['id']}] {c['case']} — running…", flush=True)
    r = run_case(c, tokens)
    results.append(r)
    for name, (ok, why) in r["deterministic"].items():
        mark = "PASS" if ok else "FAIL"
        print(f"    [{mark}] {name}" + (f" — {why}" if not ok else ""))
    if r["judge"] is not None:
        verdicts = r["judge"]["body"].get("verdicts", [])
        for v in verdicts:
            mark = "PASS" if v.get("passed") else "FAIL"
            idx = v.get("index")
            assertion = c["assertions"][idx] if isinstance(idx, int) and idx < len(c["assertions"]) else "?"
            print(f"    [{mark}] assertion[{idx}]: {assertion}")
            print(f"           evidence: {v.get('evidence','')}")

n_fail = sum(
    1
    for r in results
    for ok, _ in r["deterministic"].values()
    if ok is not True
) + sum(
    1
    for r in results
    if r["judge"] is not None
    for v in r["judge"]["body"].get("verdicts", [])
    if not v.get("passed")
)
print(f"\n=== {len(results)} case(s) run, {n_fail} failing check/assertion(s) ===")
sys.exit(1 if n_fail else 0)
PYEOF
