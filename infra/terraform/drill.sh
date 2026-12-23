#!/usr/bin/env bash
# The drill — the portability / cross-provider conformance test (ADR-0076/0083).
#
# Stands up a THROWAWAY box from the module, waits for cloud-init, proves
# `docker compose version` over SSH, prints the handoff for the full-stack drill
# (deploy.sh against it), then DESTROYS it and verifies zero residue. A module
# implementation that passes this is a valid home for a collective.
#
# This costs real money for the minutes it runs. It is built to spend cents and
# always tear down — but READ THE COST NOTE and verify teardown yourself.
#
#   ./drill.sh aws                 apply -> wait -> prove -> destroy -> verify
#   ./drill.sh aws --keep          apply -> prove, then STOP (box stays up; you pay)
#   ./drill.sh aws --destroy-only  just destroy + verify (clean up a --keep box)
#
# Env knobs:
#   DRILL_REGION        AWS region            (default: us-east-1, cheapest)
#   DRILL_INSTANCE      instance type         (default: t3.micro — smallest viable)
#   DRILL_SSH_KEY       path to PRIVATE key   (default: ~/.ssh/collective_deploy)
#   DRILL_SSH_PUBKEY    path to PUBLIC key    (default: $DRILL_SSH_KEY.pub)
#   DRILL_SSH_TIMEOUT   seconds to wait for cloud-init (default: 600 — a fresh
#                       box's apt upgrade + docker install routinely exceeds 300)
#   DRILL_BACKEND_HCL   backend config file for `tofu init`, relative to the
#                       provider dir (default: prod.backend.hcl — git-ignored;
#                       copy it from prod.backend.hcl.example and set the bucket)
#   TF                  tofu | terraform      (default: tofu, falls back to terraform)
set -euo pipefail

# --- locate tooling -----------------------------------------------------------
TF="${TF:-}"
if [ -z "$TF" ]; then
  if command -v tofu >/dev/null 2>&1; then TF=tofu
  elif command -v terraform >/dev/null 2>&1; then TF=terraform
  else echo "ERROR: neither tofu nor terraform on PATH" >&2; exit 1
  fi
fi

PROVIDER="${1:-}"
[ -n "$PROVIDER" ] || { echo "usage: drill.sh <provider> [--keep|--destroy-only]" >&2; exit 2; }
MODE="${2:-full}"

HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$HERE/providers/$PROVIDER"
[ -d "$ROOT" ] || { echo "ERROR: no provider implementation at $ROOT" >&2; exit 1; }

REGION="${DRILL_REGION:-us-east-1}"
INSTANCE="${DRILL_INSTANCE:-t3.micro}"
SSH_KEY="${DRILL_SSH_KEY:-$HOME/.ssh/collective_deploy}"
SSH_PUBKEY="${DRILL_SSH_PUBKEY:-$SSH_KEY.pub}"
SSH_TIMEOUT="${DRILL_SSH_TIMEOUT:-600}"
DEPLOY_USER="deploy"
WORKSPACE="drill"
# Backend config for `tofu init` (state bucket is per-jurisdiction, key per
# installation — ADR-0111). The drill isolates its state in the WORKSPACE above,
# so it can safely share the jurisdiction's backend.
BACKEND_HCL="${DRILL_BACKEND_HCL:-prod.backend.hcl}"
# The box resources are named "<var.name>-<workspace>-box" in a non-default
# workspace (see providers/aws/main.tf local.box_name). var.name defaults to
# "collective", so the drill box is tagged "collective-drill-box".
BOX_TAG="collective-${WORKSPACE}-box"

say()  { printf '\n\033[1m==> %s\033[0m\n' "$*"; }
loud() { printf '\n\033[1;33m%s\033[0m\n' "$*"; }
die()  { printf '\n\033[1;31mDRILL ABORTED: %s\033[0m\n' "$*" >&2; exit 1; }

# --- LOUD cost note -----------------------------------------------------------
cost_note() {
  loud "############################################################"
  loud "# THE DRILL SPENDS REAL MONEY.                             #"
  loud "# It launches a $INSTANCE in $REGION and an EBS volume."
  loud "# Full run (apply->prove->destroy) is minutes => a few cents."
  loud "# A --keep box bills until you destroy it. DON'T FORGET IT. #"
  loud "# Teardown is verified at the end; if it FAILS, clean up by #"
  loud "# hand IMMEDIATELY (see the printed describe commands).     #"
  loud "############################################################"
}

# --- teardown + verify (always reachable) -------------------------------------
destroy_and_verify() {
  say "DESTROY (workspace: $WORKSPACE)"
  ( cd "$ROOT"
    "$TF" init -reconfigure -backend-config="$BACKEND_HCL" -input=false >/dev/null
    "$TF" workspace select "$WORKSPACE" 2>/dev/null || true
    "$TF" destroy -auto-approve \
      -var "region=$REGION" -var "instance_size=$INSTANCE" \
      -var "enable_archive_read=true" \
      -var "ssh_public_key=$(cat "$SSH_PUBKEY")" \
      -var "allowed_ssh_cidrs=[\"$(curl -fsS https://checkip.amazonaws.com)/32\"]" )

  say "VERIFY zero residue"
  local tag="$BOX_TAG"
  local live
  live="$(aws ec2 describe-instances --region "$REGION" \
            --filters "Name=tag:Name,Values=$tag" \
                      "Name=instance-state-name,Values=pending,running,stopping,stopped" \
            --query 'Reservations[].Instances[].InstanceId' --output text 2>/dev/null || true)"
  if [ -n "$live" ]; then
    loud "RESIDUE: instances still present: $live"
    loud "Clean up by hand: aws ec2 terminate-instances --region $REGION --instance-ids $live"
    die "teardown verification FAILED"
  fi
  printf '  OK   no live %s instances in %s\n' "$tag" "$REGION"
  printf '  note bucket is intentionally retained (state/archive). Drill never deletes it.\n'
}

# The backend file is git-ignored (the bucket name holds the AWS account id), so
# a fresh checkout has none. Fail here, before any tofu call, with the fix — this
# includes --destroy-only, which cleans up a --keep box through the same backend.
case "$BACKEND_HCL" in /*) BACKEND_PATH="$BACKEND_HCL" ;; *) BACKEND_PATH="$ROOT/$BACKEND_HCL" ;; esac
[ -f "$BACKEND_PATH" ] || die "no $BACKEND_HCL in $ROOT: cp ${BACKEND_HCL}.example ${BACKEND_HCL} there and set the bucket (ADR-0111)"

cost_note

if [ "$MODE" = "--destroy-only" ]; then
  destroy_and_verify
  say "Done (destroy-only)."
  exit 0
fi

# --- preconditions ------------------------------------------------------------
[ -f "$SSH_PUBKEY" ] || die "no SSH public key at $SSH_PUBKEY (set DRILL_SSH_KEY / generate one)"
command -v aws >/dev/null || die "aws CLI required for the verify step"
aws sts get-caller-identity >/dev/null 2>&1 || die "no usable AWS credentials (aws sts get-caller-identity failed)"

# Lock SSH to this machine's public IP for the drill box.
MY_IP="$(curl -fsS https://checkip.amazonaws.com)"
say "APPLY throwaway box ($INSTANCE in $REGION, SSH from $MY_IP/32)"
trap 'echo; loud "interrupted — attempting teardown so you are not billed"; destroy_and_verify || true' INT TERM

START=$(date +%s)
( cd "$ROOT"
  "$TF" init -reconfigure -backend-config="$BACKEND_HCL" -input=false
  "$TF" workspace select "$WORKSPACE" 2>/dev/null || "$TF" workspace new "$WORKSPACE"
  "$TF" apply -auto-approve \
    -var "region=$REGION" -var "instance_size=$INSTANCE" \
    -var "enable_archive_read=true" \
    -var "ssh_public_key=$(cat "$SSH_PUBKEY")" \
    -var "allowed_ssh_cidrs=[\"$MY_IP/32\"]" )
APPLIED=$(date +%s)
printf '  apply took %ss\n' "$((APPLIED - START))"

IP="$(cd "$ROOT" && "$TF" output -raw public_ip)"
say "WAIT for SSH + cloud-init on $IP (timeout ${SSH_TIMEOUT}s)"
deadline=$(( $(date +%s) + SSH_TIMEOUT ))
ssh_opts=(-i "$SSH_KEY" -o StrictHostKeyChecking=accept-new -o ConnectTimeout=8 -o BatchMode=yes)
until ssh "${ssh_opts[@]}" "$DEPLOY_USER@$IP" 'test -f /var/log/collective/cloud-init.done' 2>/dev/null; do
  if [ "$(date +%s)" -ge "$deadline" ]; then
    if [ "$MODE" = "--keep" ]; then
      # --keep means keep: never auto-destroy. Hand off the box so the operator
      # can SSH in and inspect cloud-init (or just proceed — the restore drill
      # only needs SSH + docker, which may be ready before the .done marker).
      loud "cloud-init.done not seen in ${SSH_TIMEOUT}s — but --keep, so the box is LEFT UP (IP $IP)."
      loud "  SSH:     ssh -i $SSH_KEY $DEPLOY_USER@$IP"
      loud "  Inspect: sudo cloud-init status --long; sudo tail -n 80 /var/log/cloud-init-output.log"
      loud "  Destroy: $0 $PROVIDER --destroy-only"
      exit 0
    fi
    destroy_and_verify; die "cloud-init did not finish in ${SSH_TIMEOUT}s"
  fi
  printf '  waiting for cloud-init...\n'; sleep 10
done
READY=$(date +%s)
printf '  ssh+cloud-init ready after %ss\n' "$((READY - APPLIED))"

say "PROVE docker compose"
COMPOSE_VER="$(ssh "${ssh_opts[@]}" "$DEPLOY_USER@$IP" 'docker compose version' 2>&1)"
echo "  $COMPOSE_VER"
case "$COMPOSE_VER" in
  *"Docker Compose version"*) printf '  OK   compose plugin present\n' ;;
  *) destroy_and_verify; die "docker compose version did not report a version" ;;
esac

# --- handoff for the FULL-stack drill -----------------------------------------
say "HANDOFF — full-stack drill against this box"
cat <<EOF
  This proved the CONTRACT (box + docker). The full-stack drill (the ≤1h
  recovery proof, B2 slice 4) continues from here:

    export DEPLOY_HOST=$IP
    export DEPLOY_USER=$DEPLOY_USER
    scp -i $SSH_KEY infra/prod/compose.yml      $DEPLOY_USER@$IP:/opt/collective/compose.yml
    scp -i $SSH_KEY infra/prod/deploy.sh        $DEPLOY_USER@$IP:/opt/collective/deploy.sh
    # place /etc/collective/env on the box (B1; interim = hand-placed), then:
    ssh -i $SSH_KEY $DEPLOY_USER@$IP 'sudo /opt/collective/deploy.sh <tag>'

  To KEEP this box as a real deploy target instead of destroying it, re-run with
  --keep and follow docs/runbooks/lifecycle/provision.md "From drill box to deploy target".
EOF

if [ "$MODE" = "--keep" ]; then
  loud "KEEPING the box ($IP). IT IS BILLING. Destroy later: ./drill.sh $PROVIDER --destroy-only"
  trap - INT TERM
  exit 0
fi

trap - INT TERM
destroy_and_verify
END=$(date +%s)
say "DRILL PASSED — total ${END}s wall, $((END - START))s active. Box destroyed, residue verified clean."
