#!/usr/bin/env bash
# show-credentials.sh — print a Collective box's generated passwords, read from
# SSM with decryption (ADR-0112). The operator runs this with their own AWS
# credentials; the values never live on disk, in tofu state, or in Claude's
# context. This is the answer to "how do I get the generated passwords?" — NOT a
# tofu output (that would put secrets back into state, reversing ADR-0110).
#
# Surfaces:
#   - the 6 c0 demo persona passwords (gen-secrets.sh generated them)
#   - every OWNER_<SLUG>_PASSWORD provision.sh generated for a manifest owner
#
# Usage:
#   ./show-credentials.sh                 # all credentials
#   ./show-credentials.sh --region eu-...  # AWS region   (default: us-east-1)
#   ./show-credentials.sh --prefix /x      # SSM prefix    (default: /collective/prod)
set -euo pipefail

REGION="${AWS_DEFAULT_REGION:-${AWS_REGION:-us-east-1}}"
PREFIX="/collective/prod"

while [ $# -gt 0 ]; do
  case "$1" in
    --region) shift; REGION="${1:?--region requires an argument}" ;;
    --prefix) shift; PREFIX="${1:?--prefix requires an argument}" ;;
    -h|--help) sed -n '2,18p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) printf 'unknown argument: %s\n' "$1" >&2; exit 1 ;;
  esac
  shift
done

command -v aws >/dev/null 2>&1 || { echo "aws CLI is required but not on PATH." >&2; exit 1; }

get() {
  aws ssm get-parameter --region "$REGION" --name "$PREFIX/$1" \
    --with-decryption --query Parameter.Value --output text 2>/dev/null || true
}

printf '\nc0 demo personas (%s, region %s):\n' "$PREFIX" "$REGION"
for who in kai noor sam priya marcus jo; do
  upper="$(printf '%s' "$who" | tr '[:lower:]' '[:upper:]')"
  v="$(get "DEMO_${upper}_PASSWORD")"
  if [ -n "$v" ] && [ "$v" != "None" ]; then
    printf '  %-8s %s\n' "$who:" "$v"
  else
    printf '  %-8s (not set — run gen-secrets.sh)\n' "$who:"
  fi
done

printf '\nCollective owners:\n'
owners="$(aws ssm get-parameters-by-path --region "$REGION" --path "$PREFIX" --with-decryption \
  --query "Parameters[?contains(Name, '/OWNER_') && ends_with(Name, '_PASSWORD')].[Name,Value]" \
  --output text 2>/dev/null || true)"
if [ -z "$owners" ]; then
  printf '  (none yet — provision.sh generates one per manifest owner on first converge)\n'
else
  printf '%s\n' "$owners" | while IFS=$'\t' read -r name val; do
    [ -n "$name" ] || continue
    slug="${name##*/OWNER_}"; slug="${slug%_PASSWORD}"
    slug="$(printf '%s' "$slug" | tr '[:upper:]_' '[:lower:]-')"
    printf '  %-12s %s\n' "$slug:" "$val"
  done
fi
printf '\nStore these in a password manager. They are the only copies outside SSM.\n'
