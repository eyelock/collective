#!/usr/bin/env bash
# manifest-add.sh — add or update one collective in the SSM COLLECTIVES_MANIFEST,
# safely, from your laptop (AWS creds). Read-modify-write with strict JSON
# validation, so you never hand-edit the manifest (a stray newline once broke a
# whole provision). After it writes, the box converges within 5 minutes via the
# autoupdate manifest-change trigger — no SSH, no redeploy.
#
# It MERGES: for an existing slug, only the fields you pass change; everything
# else (owner, hostname, seed) is kept. For a new slug, --name is required.
#
# Usage:
#   manifest-add.sh --slug c2 --name "Collective Two" \
#     [--hostname c2.collectives.eyelock.net]   # omit → box derives <slug>.<INSTALLATION_DOMAIN>
#     [--owner-username <owner> --owner-email <owner-email> --owner-display "<Owner Name>"]
#     [--seed]                                   # opt into the demo seed (c0 ONLY)
#     [--dry-run]                                # print the new manifest, write nothing
#
# Owner password: NOT set here. provision.sh generates OWNER_<SLUG>_PASSWORD in SSM
# the first time and the owner is forced to reset it at first login; retrieve the
# one-time value with show-credentials.sh.
set -euo pipefail

REGION="${AWS_DEFAULT_REGION:-us-east-1}"
PARAM="${COLLECTIVE_MANIFEST_PARAM:-/collective/prod/COLLECTIVES_MANIFEST}"

slug="" name="" hostname="" owner_user="" owner_email="" owner_display="" seed="false"
name_set="" host_set="" owner_set="" seed_set="" dry_run="false"
die() { printf '\nmanifest-add: %s\n' "$*" >&2; exit 1; }

while [ $# -gt 0 ]; do
  case "$1" in
    --slug)           slug="$2"; shift 2 ;;
    --name)           name="$2"; name_set=1; shift 2 ;;
    --hostname)       hostname="$2"; host_set=1; shift 2 ;;
    --owner-username) owner_user="$2"; owner_set=1; shift 2 ;;
    --owner-email)    owner_email="$2"; owner_set=1; shift 2 ;;
    --owner-display)  owner_display="$2"; owner_set=1; shift 2 ;;
    --seed)           seed="true"; seed_set=1; shift ;;
    --dry-run)        dry_run="true"; shift ;;
    -h|--help)        grep '^#' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *)                die "unknown argument: $1" ;;
  esac
done

[ -n "$slug" ] || die "--slug is required"
command -v aws >/dev/null 2>&1     || die "aws CLI not on PATH"
command -v python3 >/dev/null 2>&1 || die "python3 not on PATH"

# Read the current manifest (empty string if the param doesn't exist yet).
current="$(aws ssm get-parameter --region "$REGION" --name "$PARAM" \
  --query Parameter.Value --output text 2>/dev/null || true)"
[ "$current" = "None" ] && current=""

# Merge via python: parse current (or start empty), merge the provided fields into
# the existing entry for this slug (or create one), validate, emit compact JSON.
# Fields + "was it provided" flags come through the environment so no value is ever
# interpolated into the program text.
new_manifest="$(
  M_SLUG="$slug" M_NAME="$name" M_HOSTNAME="$hostname" \
  M_OWNER_USER="$owner_user" M_OWNER_EMAIL="$owner_email" M_OWNER_DISPLAY="$owner_display" \
  M_NAME_SET="$name_set" M_HOST_SET="$host_set" M_OWNER_SET="$owner_set" M_SEED_SET="$seed_set" \
  python3 - "$current" <<'PY'
import json, os, re, sys

raw = sys.argv[1] if len(sys.argv) > 1 else ""
try:
    doc = json.loads(raw) if raw.strip() else {"collectives": []}
except json.JSONDecodeError as e:
    sys.exit(f"existing manifest in SSM is not valid JSON ({e}); fix it before editing")
if not isinstance(doc, dict) or not isinstance(doc.get("collectives"), list):
    sys.exit('existing manifest has no "collectives" array')

slug = os.environ["M_SLUG"].strip()
if not re.fullmatch(r"[a-z0-9][a-z0-9-]*", slug):
    sys.exit(f"slug {slug!r} must be lowercase alphanumeric with hyphens")

cols = doc["collectives"]
existing = next((c for c in cols if isinstance(c, dict) and c.get("slug") == slug), None)
entry = dict(existing) if existing else {}
entry["slug"] = slug

if os.environ.get("M_NAME_SET"):
    nm = os.environ["M_NAME"].strip()
    if not nm:
        sys.exit("--name cannot be empty")
    entry["name"] = nm
if not entry.get("name"):
    sys.exit(f"collective {slug!r} is new — --name is required")

if os.environ.get("M_HOST_SET"):
    host = os.environ["M_HOSTNAME"].strip()
    if host:
        entry["hostname"] = host
    else:
        entry.pop("hostname", None)  # explicit empty → clear (derive at converge)

if os.environ.get("M_OWNER_SET"):
    ou = os.environ.get("M_OWNER_USER", "").strip()
    oe = os.environ.get("M_OWNER_EMAIL", "").strip()
    if not (ou and oe):
        sys.exit("owner needs both --owner-username and --owner-email")
    entry["owner"] = {"username": ou, "email": oe,
                      "display_name": os.environ.get("M_OWNER_DISPLAY", "").strip() or ou}

if os.environ.get("M_SEED_SET"):
    entry["seed"] = True

if existing is not None:
    cols[cols.index(existing)] = entry
else:
    cols.append(entry)

print(json.dumps(doc, separators=(",", ":")))
PY
)" || die "could not build the new manifest"

if [ "$dry_run" = "true" ]; then
  printf 'DRY RUN — new manifest (not written):\n'
  printf '%s\n' "$new_manifest" | python3 -m json.tool 2>/dev/null || printf '%s\n' "$new_manifest"
  exit 0
fi

# The manifest is non-secret (slugs/names/emails/hostnames). python emitted it as
# compact single-line JSON, so there's no stray-newline hazard in --value.
aws ssm put-parameter --region "$REGION" \
  --name "$PARAM" --type String --overwrite --value "$new_manifest" >/dev/null \
  || die "failed to write $PARAM"

printf '\n✓ collective %q upserted into %s\n' "$slug" "$PARAM"
printf '  the box converges within ~5 minutes (no SSH). Watch:\n'
printf '    ssh <box> '\''sudo tail -f /var/log/collective/autoupdate.log'\''\n'
if [ -n "$owner_user" ]; then
  printf '  owner one-time password (after converge): show-credentials.sh\n'
fi
