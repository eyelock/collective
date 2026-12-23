#!/usr/bin/env bash
# aws-abstraction-check — enforce that AWS stays an infra/deploy-layer concern.
#
# S8 (0.6-closeout, #435): the platform's cost model (Graviton, Savings Plans,
# S3 lifecycle, etc.) only stays free to change if no application code ever
# imports a cloud vendor SDK directly. Today the only AWS touchpoint outside
# infra/ is a hand-rolled SigV4 client (services/registry/store_s3.go, ADR-0079)
# — deliberately NOT the vendor SDK, so a partner's S3-compatible bucket (MinIO,
# Hetzner, Backblaze B2, real AWS S3) all work through the same signer. This
# script locks that line in: services/, libs/, adapters/, and domain/ may never
# import aws-sdk-go(-v2) (Go) or aws-sdk/@aws-sdk (npm). tools/ and infra/ are
# where AWS-specific automation is expected to live (Terraform, provisioning,
# deploy scripts) and are NOT scanned.
#
# Run via: make check-aws-abstraction (wired into CI's `abstraction-check` job,
# part of the All Clear aggregate).
set -uo pipefail
# ROOT is the WORKING DIRECTORY, not the location of this script. `ynh check`
# runs a sensor from the tree under test, and `ynh check --calibrate` runs it
# from a reference fixture; a script that resolved its root from $0 would
# analyse this repository in both cases, so the fixture would prove nothing and
# --cwd would be silently ignored. Under `make`, $PWD is the repo root anyway.
REPO_ROOT="$PWD"
cd "$REPO_ROOT"

SCAN_DIRS=(services libs adapters domain)
found=0

# --- Go: import path (not comments/string literals mentioning the SDK by name,
# so ADR-0079's "aws-sdk-go-v2" prose reference doesn't false-positive) --------
# A real import is a quoted path on its own line inside an import block, or a
# single-line `import "..."` — both look like: optional alias, then a quoted
# path starting exactly with the module prefix.
GO_IMPORT_RE='^\s*[A-Za-z0-9_]*\s*"github\.com/aws/aws-sdk-go(-v2)?(/.*)?"\s*$'

for dir in "${SCAN_DIRS[@]}"; do
  [ -d "$dir" ] || continue
  while IFS= read -r f; do
    hit=$(grep -nE "$GO_IMPORT_RE" "$f" || true)
    if [ -n "$hit" ]; then
      echo "AWS SDK import in $f (application layer, must stay infra-only):"
      echo "$hit" | sed 's/^/  /'
      found=1
    fi
  done < <(find "$dir" -name "*.go" -not -path "*/node_modules/*")

  # go.mod require lines — catches a dependency pulled in without a matching
  # import line ever landing (e.g. an indirect require left behind).
  while IFS= read -r gomod; do
    hit=$(grep -nE 'github\.com/aws/aws-sdk-go(-v2)?\b' "$gomod" || true)
    if [ -n "$hit" ]; then
      echo "AWS SDK dependency in $gomod:"
      echo "$hit" | sed 's/^/  /'
      found=1
    fi
  done < <(find "$dir" -name "go.mod")
done

# --- Node/TS: aws-sdk / @aws-sdk/* import or dependency -----------------------
NODE_IMPORT_RE='(from\s+["'"'"']|require\(["'"'"'])(@aws-sdk/|aws-sdk)'

for dir in "${SCAN_DIRS[@]}"; do
  [ -d "$dir" ] || continue
  while IFS= read -r f; do
    hit=$(grep -nE "$NODE_IMPORT_RE" "$f" || true)
    if [ -n "$hit" ]; then
      echo "AWS SDK import in $f (application layer, must stay infra-only):"
      echo "$hit" | sed 's/^/  /'
      found=1
    fi
  done < <(find "$dir" -type f \( -name "*.ts" -o -name "*.tsx" -o -name "*.js" \) -not -path "*/node_modules/*" -not -path "*/dist/*")

  while IFS= read -r pkg; do
    hit=$(grep -nE '"(@aws-sdk/[a-z0-9-]+|aws-sdk)"\s*:' "$pkg" || true)
    if [ -n "$hit" ]; then
      echo "AWS SDK dependency in $pkg:"
      echo "$hit" | sed 's/^/  /'
      found=1
    fi
  done < <(find "$dir" -name "package.json" -not -path "*/node_modules/*")
done

if [ "$found" = "1" ]; then
  echo
  echo "aws-abstraction-check FAILED — AWS SDK usage found outside tools/ and infra/."
  echo "Move the AWS-specific call behind an infra/deploy-layer script, or use the"
  echo "provider-agnostic client already established for object storage (ADR-0079,"
  echo "services/registry/store_s3.go's hand-rolled SigV4 signer)."
  exit 1
fi

echo "aws-abstraction-check OK — no AWS SDK usage in services/, libs/, adapters/, or domain/."
