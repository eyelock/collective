#!/usr/bin/env bash
# 35 — Billing CLI parity (ADR-0033, billing stream #6).
#
# The billing slice already ships its HTTP + web surface (Tutorial 17) and its
# RBAC foundation (22-billing-admin-rbac.sh). This test covers the CLI verbs
# that bring the same three operations to the terminal:
#
#   collective billing policy                 GET  /v1/billing/policy  (registry, billing:read)
#   collective billing policy set …           PUT  /v1/billing/policy  (registry, billing:configure)
#   collective billing distribution           GET  /v1/usage/distribution    (meter,    billing:read)
#
# It builds the CLI from source, logs in as the seeded founding admin (kai),
# round-trips the policy through set → read, and reads the live distribution —
# asserting the distribution echoes the configured method. It then confirms the
# CLI faithfully relays the registry's authorization: a non-admin (sam) set is
# rejected, building on the same RBAC setup exercised in test 22.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"
ROOT=$(cd "$HERE/../.." && pwd)

echo "=== Tutorial 35 — Billing CLI parity =============================="

# Build the CLI once into a temp dir; each persona gets its own config dir so
# their cached tokens don't clobber each other.
BIN_DIR=$(mktemp -d)
BIN="$BIN_DIR/collective"
trap 'rm -rf "$BIN_DIR"' EXIT

step "T35.0" "Build the collective CLI from source"
if (cd "$ROOT/clients/cli" && go build -o "$BIN" .) 2>/dev/null; then
  pass
else
  fail "go build failed"
  print_summary
  exit 1
fi

# cli_as <user> <args…> — run the CLI as <user>, logging in on first use into a
# per-user config dir. Exports the same endpoints lib.sh resolved so the CLI
# subprocess talks to the dev stack.
declare -A LOGGED_IN
cli_as() {
  local user="$1"; shift
  local dir="$BIN_DIR/$user"
  if [ -z "${LOGGED_IN[$user]:-}" ]; then
    COLLECTIVE_CONFIG_DIR="$dir" KEYCLOAK_URL="$KEYCLOAK_URL" REALM="$REALM" \
      CLIENT_ID="$CLIENT_ID" "$BIN" login -user "$user" -password dev >/dev/null 2>&1
    LOGGED_IN[$user]=1
  fi
  COLLECTIVE_CONFIG_DIR="$dir" REGISTRY_URL="$REGISTRY_URL" METER_URL="$METER_URL" \
    "$BIN" "$@"
}

step "T35.1" "Admin Kai sets the cost-distribution policy via the CLI (policy set, true-cost markups)"
OUT=$(cli_as kai billing policy set -method usage_proportional -markup 1.2 -collective-key-markup 0 -partner-key-markup 0 -concierge-allocation even -currency USD)
assert_eq "usage_proportional" "$(jpath "$OUT" "['method']")"

step "T35.2" "billing policy reads back the configured method + markup"
OUT=$(cli_as kai billing policy)
assert_eq "usage_proportional" "$(jpath "$OUT" "['method']")"
assert_eq "1.2" "$(jpython "$OUT" "d['markup_multiplier']")"

step "T35.3" "billing distribution returns a well-formed split echoing the policy"
OUT=$(cli_as kai billing distribution)
assert_eq "usage_proportional" "$(jpath "$OUT" "['method']")"

step "T35.4" "...and the distribution carries the true-cost totals (billed + true)"
assert_nonempty "$(jpython "$OUT" "d['total_interactions']")"
assert_nonempty "$(jpython "$OUT" "d['total_cost']")"
assert_nonempty "$(jpython "$OUT" "d['total_true_cost']")"

step "T35.5" "billing distribution -since accepts a date filter"
OUT=$(cli_as kai billing distribution -since 2026-01-01)
assert_eq "usage_proportional" "$(jpath "$OUT" "['method']")"

# The CLI is a thin client: the registry enforces billing:configure, and the CLI
# surfaces the 403 as a non-zero exit (printOrFail → "HTTP 403"). Sam holds
# workspace.owner, not collective.admin (see test 22), so her set is denied.
step "T35.6" "Non-admin Sam's policy set is rejected (CLI relays the 403)"
if cli_as sam billing policy set -method even >/dev/null 2>&1; then
  fail "expected non-zero exit for non-admin set"
else
  pass
fi

print_summary
