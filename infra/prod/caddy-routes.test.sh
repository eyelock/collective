#!/usr/bin/env bash
# Runs the real Caddy config against stub gateway, web, registry and Keycloak
# upstreams and checks that the service-to-service paths are not public, that
# /git/ is the only registry path that is, and that of Keycloak only the sign-in
# paths are (no admin console, admin API or master realm). The HTTP checks need Docker and curl;
# without Docker they are skipped, except in CI, where they must run.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"

# suspend-c0.sh writes its own copy of the c0 routes on resume: the directives
# must match c0-routes.conf.
directives() { grep -vE '^[[:space:]]*(#|$)'; }
resumed="$(awk '/^write_active_routes\(\)/{f=1} f && /^CADDYCONF$/{exit} b{print} f && /<<.CADDYCONF./{b=1}' "$here/suspend-c0.sh")"
if ! diff <(directives < "$here/caddy/c0-routes.conf") <(directives <<<"$resumed"); then
  echo "FAIL suspend-c0.sh resume writes routes that differ from caddy/c0-routes.conf"
  exit 1
fi
echo "ok   suspend-c0.sh resume matches caddy/c0-routes.conf"

if ! docker info >/dev/null 2>&1; then
  if [ -n "${CI:-}" ]; then echo "FAIL Docker is not available, and CI must run these checks"; exit 1; fi
  echo "SKIP Caddy route checks: Docker is not available"
  exit 0
fi

id="caddy-routes-test-$$"
tmp="$(mktemp -d)"
cleanup() {
  docker rm -f "$id-stub" "$id-keycloak" "$id-caddy" "$id-registry-edge" "$id-registry-prod" >/dev/null 2>&1 || true
  docker network rm "$id" >/dev/null 2>&1 || true
  rm -rf "$tmp"
}
trap cleanup EXIT
cat > "$tmp/Caddyfile" <<'STUB'
{
	auto_https off
	admin off
}
:7100 {
	respond "GATEWAY"
}
:7500 {
	respond "WEB"
}
STUB
docker network create "$id" >/dev/null
docker run -d --name "$id-stub" --network "$id" \
  --network-alias prod-gateway --network-alias edge-gateway \
  --network-alias prod-web --network-alias edge-web \
  -v "$tmp/Caddyfile:/etc/caddy/Caddyfile:ro" caddy:2 >/dev/null
# The Keycloak stub echoes what arrived.
printf '{\n\tauto_https off\n\tadmin off\n}\n:8080 {\n\trespond "KEYCLOAK {method} {uri}"\n}\n' > "$tmp/Caddyfile.keycloak"
docker run -d --name "$id-keycloak" --network "$id" --network-alias keycloak \
  -v "$tmp/Caddyfile.keycloak:/etc/caddy/Caddyfile:ro" caddy:2 >/dev/null
# One registry stub per channel: the body names the channel and echoes what arrived.
for channel in edge prod; do
  printf '{\n\tauto_https off\n\tadmin off\n}\n:7101 {\n\trespond "REGISTRY %s {method} {uri}"\n}\n' "$channel" > "$tmp/Caddyfile.$channel"
  docker run -d --name "$id-registry-$channel" --network "$id" --network-alias "$channel-registry" \
    -v "$tmp/Caddyfile.$channel:/etc/caddy/Caddyfile:ro" caddy:2 >/dev/null
done
docker run -d --name "$id-caddy" --network "$id" -p 127.0.0.1::80 \
  -e COLLECTIVE_INGRESS_TLS=pending -v "$here/caddy:/etc/caddy:ro" caddy:2 >/dev/null
base="http://$(docker port "$id-caddy" 80/tcp | head -1)"
ready=""
for _ in $(seq 1 40); do
  [ "$(curl -s -m 1 "$base/health" || true)" = GATEWAY ] &&
    docker exec "$id-caddy" wget -q -O /dev/null http://keycloak:8080/ &&
    docker exec "$id-caddy" wget -q -O /dev/null http://edge-registry:7101/ &&
    docker exec "$id-caddy" wget -q -O /dev/null http://prod-registry:7101/ && { ready=1; break; }
  sleep 0.25
done
[ -n "$ready" ] || { echo "FAIL the stubs did not become ready"; exit 1; }

fails=0
check() { # <host> <method> <path> <public|closed>
  local code body got=closed
  body="$(curl -s -m 5 --path-as-is -X "$2" -H "Host: $1" -w '\n%{http_code}' "$base$3")"
  code="${body##*$'\n'}"
  case "$body" in GATEWAY*) got=public ;; esac
  if [ "$got" = "$4" ] && { [ "$4" = public ] || [ "$code" = 404 ]; }; then echo "ok   $1 $2 $3 $got $code"
  else echo "FAIL $1 $2 $3 is $got ($code), want $4"; fails=$((fails + 1)); fi
}
# /git/ is the registry's bundle endpoint (ADR-0062), and its only public path.
reaches() { # <host> <method> <path> <channel>: the registry gets the path unchanged
  local body
  body="$(curl -s -m 5 --path-as-is -X "$2" -H "Host: $1" "$base$3")"
  if [ "$body" = "REGISTRY $4 $2 $3" ]; then echo "ok   $1 $2 $3 -> $4 registry"
  else echo "FAIL $1 $2 $3 answered '${body:0:60}', want the $4 registry"; fails=$((fails + 1)); fi
}
avoids() { # <host> <method> <path>: never reaches the registry
  local body
  body="$(curl -s -m 5 --path-as-is -X "$2" -H "Host: $1" -w '\n%{http_code}' "$base$3")"
  case "$body" in
    REGISTRY*) echo "FAIL $1 $2 $3 reached the registry: '${body%$'\n'*}'"; fails=$((fails + 1)) ;;
    *$'\n'000) echo "FAIL $1 $2 $3 got no answer"; fails=$((fails + 1)) ;;
    *) echo "ok   $1 $2 $3 not the registry (${body//$'\n'/ })" ;;
  esac
}
signs_in() { # <host> <method> <path>: Keycloak gets the path unchanged
  local body
  body="$(curl -s -m 5 --path-as-is -X "$2" -H "Host: $1" "$base$3")"
  if [ "$body" = "KEYCLOAK $2 $3" ]; then echo "ok   $1 $2 $3 -> keycloak"
  else echo "FAIL $1 $2 $3 answered '${body:0:60}', want Keycloak"; fails=$((fails + 1)); fi
}
shut() { # <host> <method> <path>: a 404 from Caddy, never Keycloak
  local body
  body="$(curl -s -m 5 --path-as-is -X "$2" -H "Host: $1" -w '\n%{http_code}' "$base$3")"
  if [ "${body##*$'\n'}" = 404 ] && [[ "$body" != KEYCLOAK* ]]; then echo "ok   $1 $2 $3 closed 404"
  else echo "FAIL $1 $2 $3 is not closed: '${body//$'\n'/ }'"; fails=$((fails + 1)); fi
}
unseen() { # <host> <method> <path>: never reaches Keycloak
  local body
  body="$(curl -s -m 5 --path-as-is -X "$2" -H "Host: $1" -w '\n%{http_code}' "$base$3")"
  case "$body" in
    KEYCLOAK*) echo "FAIL $1 $2 $3 reached Keycloak: '${body%$'\n'*}'"; fails=$((fails + 1)) ;;
    *$'\n'000) echo "FAIL $1 $2 $3 got no answer"; fails=$((fails + 1)) ;;
    *) echo "ok   $1 $2 $3 not Keycloak (${body//$'\n'/ })" ;;
  esac
}
# The c0 production name redirects to HTTPS on :80, so c0 is reached by its
# acceptance alias and every other collective by the default block.
for host in c0.acceptance.local other.local; do
  signs_in "$host" GET /auth/realms/c0/.well-known/openid-configuration
  signs_in "$host" GET "/auth/realms/c0/protocol/openid-connect/auth?client_id=collective-platform&redirect_uri=https%3A%2F%2Fc0.example%2Fauth%2Fcallback&state=a..b"
  signs_in "$host" POST /auth/realms/c0/protocol/openid-connect/token
  signs_in "$host" GET /auth/realms/c0/protocol/openid-connect/certs
  signs_in "$host" GET "/auth/realms/c0/protocol/openid-connect/logout?id_token_hint=x.y.z"
  signs_in "$host" POST "/auth/realms/c1/login-actions/authenticate?session_code=a&execution=b"
  signs_in "$host" GET "/auth/realms/c0/login-actions/action-token?key=a.b.c"
  signs_in "$host" GET /auth/realms/c0/account/
  signs_in "$host" GET /auth/resources/abc12/login/keycloak/css/login.css
  signs_in "$host" GET /auth/resources/abc12/common/keycloak/node_modules/@patternfly/patternfly/patternfly.min.css

  for path in \
    /auth /auth/ /auth/admin /auth/admin/ /auth/admin/master/console/ /auth/admin/c0/console/ \
    /auth/admin/realms /auth/admin/realms/c0/users /auth/admin/serverinfo /AUTH/ADMIN/ \
    /auth/metrics /auth/health /auth/welcome \
    /auth/realms/master /auth/realms/master/.well-known/openid-configuration \
    /auth/realms/MASTER/account/ /auth/%61dmin/ /auth/admin%2f /auth%2fadmin/ \
    /auth//admin/ //auth/admin/ /auth/./admin/ /auth/x/../admin/ /x/../auth/admin/ \
    /auth/realms/../admin/ /auth/resources/../admin/ /auth/realms/c0/../../admin/ \
    /auth/realms/c0/../master/ /auth/realms//master/ /auth/realms/%6daster/ \
    /auth/realms/%2e%2e/admin/ /auth/realms/%2E%2E/admin/ /auth/realms/.%2e/admin/ \
    /auth/realms/..%2fadmin/ /auth/realms/%252e%252e/admin/ \
    "/auth/realms/..;/admin/" "/auth/realms/master;x=1/" /auth/realms/..%3b/admin/ \
    "/auth/realms/..\\admin\\" /auth/realms/..%5cadmin/; do
    shut "$host" GET "$path"
  done
  shut "$host" POST /auth/realms/master/protocol/openid-connect/token
  shut "$host" POST /auth/admin/realms
  # These clean to a path outside /auth: whoever answers, it is not Keycloak.
  for path in /auth/../admin/ /auth/%2e%2e/admin/ /auth/..%2fadmin/ /auth%2f..%2fadmin /auth/resources/..%2f..%2fadmin/ /v1/../admin/; do
    unseen "$host" GET "$path"
  done
done
for pair in c0.acceptance.local:edge other.local:prod; do
  host="${pair%:*}" channel="${pair#*:}"
  reaches "$host" GET /git/.well-known/signing-key "$channel"
  reaches "$host" GET "/git/c0/kai/info/refs?service=git-upload-pack" "$channel"
  reaches "$host" POST /git/c0/kai/git-upload-pack "$channel"
  reaches "$host" GET "/git/c0/kai?format=zip" "$channel"
  # The address that names a plugin, as the web UI shows it.
  plugin=6f1c2b9e-0000-4000-8000-000000000002
  reaches "$host" GET "/git/c0/kai/$plugin/info/refs?service=git-upload-pack" "$channel"
  reaches "$host" POST "/git/c0/kai/$plugin/git-upload-pack" "$channel"
  reaches "$host" GET "/git/c0/kai/$plugin?format=zip" "$channel"
  reaches "$host" GET "/git/6f1c2b9e-0000-4000-8000-000000000001/a_b-c.d?format=zip" "$channel"
  # Everything else stays where it was.
  for path in / /login /git /git/ /gitea/x "/login?next=/git/c0/kai"; do
    [ "$(curl -s -m 5 -H "Host: $host" "$base$path")" = WEB ] && echo "ok   $host GET $path -> web" ||
      { echo "FAIL $host GET $path does not reach web"; fails=$((fails + 1)); }
  done
  avoids "$host" GET /v1/agents
  avoids "$host" GET /health
  # Path tricks: nothing may turn a /git/ request into another registry path, or
  # another path into a registry one.
  for path in \
    /git/../v1/agents /git/c0/../../v1/agents /git/./../v1/agents \
    /git/%2e%2e/v1/agents /git/%2E%2E/v1/agents /git/.%2e/v1/agents \
    /git/..%2fv1%2fagents /git%2f..%2fv1%2fagents /git/%252e%252e/v1/agents \
    "/git/..\\v1\\agents" /git/..%5cv1%5cagents "/git/..;/v1/agents" \
    //git/../v1/agents /git//../v1/agents \
    /v1/../git/c0/kai /v1/%2e%2e/git/c0/kai "/v1/agents/x%2F..%2F..%2F..%2Fgit%2Fc0%2Fkai" \
    "/v1/partners/x%2F..%2F..%2F..%2Fgit%2Fc0%2Fkai/marketplace.json" \
    /%2e%2e/git/c0/kai /x/../git/c0/kai /git/c0/kai/..%2F..%2F..%2Fv1%2Fagents \
    /git/c0/%6bai /GIT/c0/kai; do
    avoids "$host" GET "$path"
  done
done
for host in c0.acceptance.local other.local; do
  check "$host" GET /health public
  check "$host" GET /v1/agents public
  check "$host" GET /v1/.well-known/jwks.json public
  check "$host" POST /v1/internal/release-announce public # the release workflow calls it from outside
  check "$host" GET /v1/internal closed
  check "$host" POST /v1/internal/release-announce/ closed
  check "$host" POST /v1/internal/dispatch closed
  check "$host" POST /v1/internal/deliver closed
  check "$host" GET /v1/internal/email-notification-sender closed
  check "$host" POST /v1/internal/gold-sweep closed
  check "$host" POST /v1/%69nternal/deliver closed
  check "$host" POST /v1//internal/deliver closed
  check "$host" POST /v1/x/../internal/deliver closed
done
[ "$fails" -eq 0 ] || { echo "$fails check(s) failed"; exit 1; }
