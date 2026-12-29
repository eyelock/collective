#!/usr/bin/env bash
# DKIM-sign one email for a development stack, over From, To, Subject,
# Message-Id, X-Collective-Subject-ID and X-Collective-Reply-Token (each on one
# line; a field the message lacks is left out). Reads the message on stdin
# (headers, a blank line, body) and writes it, signed and CRLF-terminated, to
# stdout. The signing key is made on first use and its public record is added to
# the file the notifier reads (INBOUND_DKIM_RECORDS_FILE), standing in for DNS.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
records="${INBOUND_DKIM_RECORDS_FILE:-$ROOT/infra/dev/dkim-records}"
key="$records.key"

message=$(cat)
headers=$(printf '%s\n' "$message" | sed '/^$/,$d')
body=$(printf '%s\n' "$message" | sed '1,/^$/d')
from=$(printf '%s\n' "$headers" | sed -n 's/^From:[[:space:]]*//p')
domain="${from##*@}"
domain="${domain%>}"

# infra/dev has no tracked file, so a clean checkout does not have it.
mkdir -p "$(dirname "$records")"
# genrsa reports progress on stderr, so show it only when it fails.
[ -f "$key" ] || err=$(openssl genrsa -out "$key" 2048 2>&1) || { printf '%s\n' "$err" >&2; exit 1; }
name="e2e._domainkey.$domain"
if ! grep -qs "^$name " "$records"; then
  printf '%s v=DKIM1; k=rsa; p=%s\n' "$name" \
    "$(openssl rsa -in "$key" -pubout -outform DER 2>/dev/null | openssl base64 -A)" >> "$records"
fi

crlf() { printf '%s\n' "$1" | awk '{printf "%s\r\n", $0}'; }
bh=$(crlf "$body" | openssl dgst -sha256 -binary | openssl base64 -A)
# The signed headers, in relaxed canonical form (RFC 6376 section 3.4.2).
names="" signed=""
for name in from to subject message-id x-collective-subject-id x-collective-reply-token; do
  line=$(printf '%s\n' "$headers" | awk -v want="$name" '
    { colon = index($0, ":") }
    colon && tolower(substr($0, 1, colon - 1)) == want {
      value = substr($0, colon + 1)
      gsub(/[ \t]+/, " ", value); sub(/^ /, "", value); sub(/ $/, "", value)
      print want ":" value
      exit
    }')
  [ -n "$line" ] || continue
  names+="${names:+:}$name"
  signed+="$line"$'\r\n'
done
signature="v=1; a=rsa-sha256; c=relaxed/simple; d=$domain; s=e2e; h=$names; bh=$bh; b="
b=$(printf '%sdkim-signature:%s' "$signed" "$signature" |
  openssl dgst -sha256 -sign "$key" | openssl base64 -A)

printf 'DKIM-Signature: %s%s\r\n' "$signature" "$b"
crlf "$headers"
printf '\r\n'
crlf "$body"
