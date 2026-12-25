#!/usr/bin/env bash
# backup-verify.test.sh — proves backup-verify.sh finds the pgBackRest sidecar on
# both box layouts without being told, says when archive writes are off, and
# pages the ops topic on failure. No docker, no AWS: both are stubs.
set -uo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
T="$(mktemp -d)"; trap 'rm -rf "${T:?}"' EXIT
mkdir -p "$T/bin"
# STUB_CONTAINERS: space-separated "name:state" pairs that exist on the box.
cat > "$T/bin/docker" <<'STUB'
#!/usr/bin/env bash
case "$1" in
  ps) for c in $STUB_CONTAINERS; do echo "${c%%:*}"; done ;;
  inspect)
    for c in $STUB_CONTAINERS; do
      [ "${c%%:*}" = "${!#}" ] && { echo "${c#*:}"; exit 0; }
    done
    exit 1 ;;
  exec)
    echo "exec $2" >>"$STUB_LOG"
    case "$*" in
      *" info "*) echo '[{"backup":[{"type":"full"}]}]' ;;
      *pg_controldata*) echo "Database cluster state:  in production" ;;
    esac ;;
esac
exit 0
STUB
cat > "$T/bin/aws" <<'STUB'
#!/usr/bin/env bash
case "$1" in
  ssm) echo "arn:from-ssm" ;;
  sns) echo "sns $*" >>"$STUB_LOG" ;;
esac
STUB
chmod +x "$T/bin/"*

fails=0
ck()  { if [ "$2" = "$3" ]; then echo "ok   $1"; else echo "FAIL $1: want [$2] got [$3]"; fails=$((fails+1)); fi; }
has() { case "$2" in *"$3"*) echo "ok   $1" ;; *) echo "FAIL $1: [$3] not in [$2]"; fails=$((fails+1)) ;; esac; }

# run CONTAINERS — a fresh run against $T/etc; sets out, rc, calls.
run() {
  : >"$T/log"
  out="$(env -u PGBACKREST_CONTAINER -u COLLECTIVE_ENV_FILE -u COLLECTIVE_INFRA_PG_CONTAINER \
    -u COLLECTIVE_INFRA_PGBACKREST_CONTAINER STUB_CONTAINERS="$1" STUB_LOG="$T/log" \
    COLLECTIVE_CONF_DIR="$T/etc" PATH="$T/bin:$PATH" "$HERE/backup-verify.sh" 2>&1)"; rc=$?
  calls="$(cat "$T/log")"
}
box() { rm -rf "${T:?}/etc"; mkdir -p "$T/etc"; }
used() { printf '%s\n' "$calls" | awk '$1=="exec"{print $2}' | sort -u | tr '\n' ' '; }

box
run "collective-prod-postgres-1:running collective-prod-pgbackrest-1:running"
ck "single-stack passes" 0 "$rc"
ck "single-stack uses its own sidecar" "collective-prod-pgbackrest-1 " "$(used)"

box; : >"$T/etc/infra.env"
run "collective-infra-postgres-1:running collective-infra-pgbackrest-1:running"
ck "three-layer passes" 0 "$rc"
ck "three-layer uses the infra sidecar" "collective-infra-pgbackrest-1 " "$(used)"

box
run "collective-infra-postgres-1:running collective-infra-pgbackrest-1:running"
ck "three-layer is known by its containers too" "collective-infra-pgbackrest-1 " "$(used)"

box; : >"$T/etc/infra.env"; printf 'COLLECTIVE_ARCHIVE_WRITE="false"\n' >"$T/etc/bootstrap.conf"
run "collective-infra-postgres-1:running"
ck "writes off fails" 1 "$rc"
has "writes off says why" "$out" "archive writes are off"

box; : >"$T/etc/infra.env"; printf 'COLLECTIVE_ARCHIVE_WRITE="true"\n' >"$T/etc/bootstrap.conf"
printf 'ALERT_TOPIC_ARN=arn:from-env\n' >"$T/etc/prod.env"
run "collective-infra-postgres-1:running collective-infra-pgbackrest-1:restarting"
ck "restarting sidecar fails" 1 "$rc"
has "restarting sidecar is named with its state" "$out" "'collective-infra-pgbackrest-1' is not running (three-layer box, state: restarting)"
has "failure pages the topic in prod.env" "$calls" "--topic-arn arn:from-env"

box
run "collective-prod-postgres-1:running"
has "missing sidecar is reported" "$out" "state: no such container"
has "with no env-file the topic comes from SSM" "$calls" "--topic-arn arn:from-ssm"

[ "$fails" = 0 ] && echo "ALL PASSED" || { echo "$fails FAILED"; exit 1; }
