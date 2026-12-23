#!/usr/bin/env bash
# Offline tests for fetch-backup-config.sh (ADR-0108). No AWS required: a MOCK
# `aws` on PATH emits canned SSM parameter values, so the fetch + idempotent
# env-file merge is proven without an account. Run: ./fetch-backup-config.test.sh
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
SHIM="$HERE/fetch-backup-config.sh"
PASS=0; FAIL=0
ok()    { printf '  ok   %s\n' "$*"; PASS=$((PASS + 1)); }
bad()   { printf '  FAIL %s\n' "$*" >&2; FAIL=$((FAIL + 1)); }
check() { if eval "$2"; then ok "$1"; else bad "$1 — assertion failed: $2"; fi; }

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

# A cipher value deliberately full of base64 specials (+ / =) to prove the merge
# preserves it byte-for-byte (no sed interpolation hazard).
CIPHER='aB3+xY/9zK=Q12wErT8+9/0='

# --- mock aws: dispatch on --name, return canned values; error on "absent" ----
MOCKBIN="$WORK/bin"; mkdir -p "$MOCKBIN"
cat > "$MOCKBIN/aws" <<MOCK
#!/usr/bin/env bash
set -euo pipefail
name=""
while [ \$# -gt 0 ]; do
  case "\$1" in
    --name) name="\$2"; shift 2 ;;
    *) shift ;;
  esac
done
key="\${name##*/}"
case "\$key" in
  PGBACKREST_REPO1_TYPE)           echo "s3" ;;
  PGBACKREST_REPO1_S3_BUCKET)      echo "collective-archive-123456789012" ;;
  PGBACKREST_REPO1_S3_REGION)      echo "us-east-1" ;;
  PGBACKREST_REPO1_S3_ENDPOINT)    echo "s3.us-east-1.amazonaws.com" ;;
  PGBACKREST_REPO1_PATH)           echo "/pgbackrest" ;;
  PGBACKREST_REPO1_S3_KEY_TYPE)    echo "auto" ;;
  PGBACKREST_REPO1_CIPHER_TYPE)    echo "aes-256-cbc" ;;
  PGBACKREST_REPO1_CIPHER_PASS)    echo "$CIPHER" ;;
  PGBACKREST_REPO1_RETENTION_FULL) echo "7" ;;
  *) echo "An error occurred (ParameterNotFound)" >&2; exit 255 ;;
esac
MOCK
chmod +x "$MOCKBIN/aws"

count_line() { grep -c "^$1=" "$2" || true; }
val_of()     { grep -m1 "^$1=" "$2" | cut -d= -f2- || true; }

# =============================================================================
echo "== full fetch + merge =="
ENVF="$WORK/env"
# Pre-existing, unrelated lines that MUST survive untouched, plus one stale
# backup line that MUST be replaced (not duplicated).
cat > "$ENVF" <<EOF
INSTALLATION_DOMAIN=collectives.example.net
POSTGRES_PASSWORD=keepme
PGBACKREST_REPO1_TYPE=STALE
EOF
chmod 644 "$ENVF"

PATH="$MOCKBIN:$PATH" ENV_FILE="$ENVF" "$SHIM" >/dev/null

check "all 9 backup keys present" \
  "[ \"\$(grep -c '^PGBACKREST_REPO1_' \"$ENVF\")\" -eq 9 ]"
check "stale TYPE replaced with s3 (exactly one line)" \
  "[ \"\$(count_line PGBACKREST_REPO1_TYPE \"$ENVF\")\" -eq 1 ] && [ \"\$(val_of PGBACKREST_REPO1_TYPE \"$ENVF\")\" = s3 ]"
check "cipher pass preserved byte-for-byte (+ / =)" \
  "[ \"\$(val_of PGBACKREST_REPO1_CIPHER_PASS \"$ENVF\")\" = '$CIPHER' ]"
check "path value with leading slash intact" \
  "[ \"\$(val_of PGBACKREST_REPO1_PATH \"$ENVF\")\" = /pgbackrest ]"
check "unrelated INSTALLATION_DOMAIN untouched" \
  "grep -qx 'INSTALLATION_DOMAIN=collectives.example.net' \"$ENVF\""
check "unrelated POSTGRES_PASSWORD untouched" \
  "grep -qx 'POSTGRES_PASSWORD=keepme' \"$ENVF\""
check "env-file is chmod 600" \
  "[ \"\$(stat -c '%a' \"$ENVF\" 2>/dev/null || stat -f '%Lp' \"$ENVF\")\" = 600 ]"

echo "== idempotent re-run (no duplicates) =="
PATH="$MOCKBIN:$PATH" ENV_FILE="$ENVF" "$SHIM" >/dev/null
check "still exactly one CIPHER_PASS line after re-run" \
  "[ \"\$(count_line PGBACKREST_REPO1_CIPHER_PASS \"$ENVF\")\" -eq 1 ]"
check "still 9 backup keys after re-run" \
  "[ \"\$(grep -c '^PGBACKREST_REPO1_' \"$ENVF\")\" -eq 9 ]"

echo "== absent param is skipped, not written as None =="
# A mock that 404s the cipher; the shim must skip it and merge the other 8.
cat > "$MOCKBIN/aws" <<'MOCK2'
#!/usr/bin/env bash
set -euo pipefail
name=""
while [ $# -gt 0 ]; do case "$1" in --name) name="$2"; shift 2 ;; *) shift ;; esac; done
key="${name##*/}"
case "$key" in
  PGBACKREST_REPO1_TYPE)           echo "s3" ;;
  PGBACKREST_REPO1_S3_BUCKET)      echo "b" ;;
  PGBACKREST_REPO1_S3_REGION)      echo "us-east-1" ;;
  PGBACKREST_REPO1_S3_ENDPOINT)    echo "s3.us-east-1.amazonaws.com" ;;
  PGBACKREST_REPO1_PATH)           echo "/pgbackrest" ;;
  PGBACKREST_REPO1_S3_KEY_TYPE)    echo "auto" ;;
  PGBACKREST_REPO1_CIPHER_TYPE)    echo "aes-256-cbc" ;;
  PGBACKREST_REPO1_RETENTION_FULL) echo "7" ;;
  *) echo "ParameterNotFound" >&2; exit 255 ;;  # incl. CIPHER_PASS
esac
MOCK2
chmod +x "$MOCKBIN/aws"
ENVF2="$WORK/env2"; printf 'KEEP=1\n' > "$ENVF2"
PATH="$MOCKBIN:$PATH" ENV_FILE="$ENVF2" "$SHIM" >/dev/null
check "absent cipher is not written" \
  "! grep -q '^PGBACKREST_REPO1_CIPHER_PASS=' \"$ENVF2\""
check "no literal 'None' value leaked into env" \
  "! grep -q '=None\$' \"$ENVF2\""
check "the 8 available keys still merged" \
  "[ \"\$(grep -c '^PGBACKREST_REPO1_' \"$ENVF2\")\" -eq 8 ]"

echo "== no aws on PATH → no-op, exit 0, file unchanged =="
ENVF3="$WORK/env3"; printf 'ONLY=ME\n' > "$ENVF3"
before="$(cat "$ENVF3")"
set +e
PATH="/usr/bin:/bin" ENV_FILE="$ENVF3" bash "$SHIM" >/dev/null 2>&1
rc=$?
set -e
check "exits 0 when aws is absent" "[ $rc -eq 0 ]"
check "env-file unchanged when aws is absent" "[ \"\$(cat \"$ENVF3\")\" = \"$before\" ]"

echo "== missing env-file → no-op, exit 0 =="
set +e
PATH="$MOCKBIN:$PATH" ENV_FILE="$WORK/does-not-exist" "$SHIM" >/dev/null 2>&1
rc=$?
set -e
check "exits 0 when env-file is missing" "[ $rc -eq 0 ]"

# =============================================================================
printf '\n%d passed, %d failed\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ]
