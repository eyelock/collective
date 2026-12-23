#!/usr/bin/env bash
# Validate docs/feature-reference/ against docs/feature-reference/order.yaml.
# Fails if any slug in order.yaml has no matching .md file, or any .md file
# (excluding README.md and manual-test-plan.md) has no matching entry in order.yaml.
# Run via: make docs-check

set -euo pipefail
# ROOT is the WORKING DIRECTORY, not the location of this script. `ynh check`
# runs a sensor from the tree under test, and `ynh check --calibrate` runs it
# from a reference fixture; a script that resolved its root from $0 would
# analyse this repository in both cases, so the fixture would prove nothing and
# --cwd would be silently ignored. Under `make`, $PWD is the repo root anyway.
REPO_ROOT="$PWD"
TUTORIAL_DIR="$REPO_ROOT/docs/feature-reference"
ORDER_YAML="$TUTORIAL_DIR/order.yaml"

if ! command -v python3 &>/dev/null; then
  echo "docs-check: python3 required" >&2
  exit 2
fi

# As a sensor this runs against arbitrary trees, including commits from before
# these docs existed. "There is nothing here to validate" is not a clean bill of
# health, and it is not a finding either — it means the check could not run.
# Exit 2 says so; ynh reads that as a broken gate rather than a pass (ynh#294).
if [ ! -f "$ORDER_YAML" ]; then
  echo "docs-check: no docs/feature-reference/order.yaml in $REPO_ROOT — nothing to validate here" >&2
  exit 2
fi

python3 - "$TUTORIAL_DIR" "$ORDER_YAML" <<'PYEOF'
import sys, os, re

tutorial_dir, order_yaml = sys.argv[1], sys.argv[2]

# Parse slugs from order.yaml (no external deps — just grep for "slug:" lines)
manifest_slugs = []
with open(order_yaml) as f:
    for line in f:
        m = re.search(r'slug:\s+"?([a-z][a-z0-9-]+)"?', line)
        if m:
            manifest_slugs.append(m.group(1))

# Actual .md files (excluding README.md, manual-test-plan.md, order.yaml)
SKIP = {"README.md", "manual-test-plan.md"}
actual_slugs = sorted(
    os.path.splitext(f)[0]
    for f in os.listdir(tutorial_dir)
    if f.endswith(".md") and f not in SKIP
)

manifest_set = set(manifest_slugs)
actual_set   = set(actual_slugs)

errors = []
for slug in manifest_slugs:
    if slug not in actual_set:
        errors.append(f"  MISSING FILE  docs/feature-reference/{slug}.md  (in order.yaml but no file)")
for slug in sorted(actual_set - manifest_set):
    errors.append(f"  MISSING ENTRY  slug: {slug}  (file exists but not in order.yaml)")

if errors:
    print("docs-check FAILED:")
    for e in errors:
        print(e)
    sys.exit(1)

print(f"docs-check OK — {len(manifest_slugs)} tutorials in order.yaml match {len(actual_slugs)} files")
PYEOF
