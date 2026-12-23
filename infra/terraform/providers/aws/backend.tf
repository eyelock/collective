# State backend: S3 with the NATIVE S3 lockfile (no DynamoDB).
#
# Why native lockfile, not a DynamoDB lock table:
#   - OpenTofu 1.10+ / Terraform 1.11+ support `use_lockfile = true`, which takes
#     a lock by writing <key>.tflock in the SAME bucket — no second resource to
#     provision, pay for, or tear down. A single operator per box has no
#     contention that a DynamoDB table would solve.
#   - It keeps the bootstrap small (the two buckets are its only resources).
#
# State encryption: the bucket is SSE-encrypted (bootstrap sets this), so state is
# encrypted at rest. As of #249/ADR-0110 no secret VALUES live in state at all —
# it is infra metadata only — so the residency stakes are low; OpenTofu's native
# client-side `encryption {}` block is available for defence-in-depth if wanted.
#
# CHICKEN-AND-EGG: the state bucket can't be created by the backend that stores
# its own state in it. bootstrap/ creates it ONCE per account (a local-state root)
# before the first `tofu init` here. See infra/terraform/bootstrap/README.md.
#
# MANY BOXES, ONE BACKEND (ADR-0111): there is one tfstate bucket per JURISDICTION
# (here AWS / us-east-1). Its name holds the AWS account id, so it is NOT committed:
# each operator keeps it, with the per-BOX `key`, in a git-ignored
# `<installation>.backend.hcl` copied from `<installation>.backend.hcl.example`
# (prod, a future EU box, staging, a dedicated-tenant box):
#
#   cp prod.backend.hcl.example prod.backend.hcl   # then set bucket
#   tofu init  -backend-config=prod.backend.hcl    # key = aws/prod/box.tfstate
#   tofu apply -var-file=prod.tfvars -var-file=prod.local.tfvars
#
# `region` here is where STATE lives (the bucket's region) — NOT the box's region
# (that is var.region in <installation>.tfvars, and may differ per box).
#
# A second AWS ACCOUNT (a distinct installation) sets its own bucket in its own
# backend file; nothing here changes.

terraform {
  backend "s3" {
    region       = "us-east-1"
    use_lockfile = true
    encrypt      = true
    # bucket + key supplied per box via -backend-config=<installation>.backend.hcl
  }
}
