# ADR-0172 — Gate the box behind `terraform.workspace != "default"`

**Status:** Proposed
**Implementation:** In this PR
**Date:** 2026-07-09
**Closes:** #563
**Builds on:** ADR-0110/ADR-0111 (S3 state backend, per-jurisdiction bucket, per-box `key`), ADR-0163 (three-layer box)

---

## Context

`infra/terraform/providers/aws` is one root module, one state, applied under a small set of OpenTofu **workspaces**: `default`, plus named workspaces for each box. Two categories of resource live in it: account-level singletons (Route53, KMS, SNS, SSM backup-config — already gated `&& terraform.workspace == "default"`, most recently #579), and the box itself (instance, security group, IAM role/instance-profile/policies, key pair, EBS volume + attachment) — which had **no** workspace gating at all.

That gap had two effects:

1. **#563.** A targeted destroy of `aws_instance.box` also pulled the Route53 records into the destroy set, because box and DNS shared one dependency graph.
2. **Duplicate box.** Without workspace gating, an apply in the `default` workspace would create a second box.

An earlier draft of this ADR proposed splitting the module into two Terraform root modules/states (`foundation` + `box`) to make the class of risk behind #563 structurally impossible. Surveying every file to scope that split surfaced real, specific coupling the sketch hadn't accounted for: `operators.tf` (#293)'s support/observe IAM policies, `cloudwatch.tf`, and `alerts.tf` all reference `aws_instance.box.arn` to scope least-privilege access to exactly this box. That makes the dependency genuinely bidirectional — `box` needs `foundation`'s KMS key to boot, but `foundation`'s new operator policies need `box`'s instance ARN — which flips the assumed apply order and turns a documentation-sized change into a multi-slice migration with real live-state-ordering risk of its own. That cost is disproportionate to the risk being removed, especially since the #563 path only fires during a rare, deliberate operation (a targeted destroy during a decommission), not during an accidental blanket apply.

## Decision

Gate every box-scoped resource the same way DNS and KMS are already gated — reusing the exact pattern already established in this file, inverted:

```hcl
count = terraform.workspace != "default" ? 1 : 0
```

Applies to: `aws_instance.box`, `aws_security_group.box`, `aws_key_pair.deploy`, `aws_ebs_volume.data`, `aws_volume_attachment.data`, `aws_iam_role.box`, `aws_iam_instance_profile.box`, and the box's IAM role policies (`box_secrets`, `box_archive_read`, `box_backups`) in `secrets.tf`/`backups.tf`.

For resources that already exist in a non-default workspace (so `count = 1` either way), the conversion from a plain resource to `resource[0]` is an **address rename only** — handled with `moved` blocks, Terraform's declarative mechanism for this exact case, verified by `tofu plan` before any real change:

```hcl
moved {
  from = aws_instance.box
  to   = aws_instance.box[0]
}
```

No manual `terraform state mv`, no live destroy/create, no cross-module remote-state wiring, no apply-ordering hazard. Every reference to the box elsewhere in the module (`aws_instance.box.public_ip` in `outputs.tf` and the DNS fallback, `aws_iam_role.box[0]` already used throughout `secrets.tf`/`backups.tf`/`alerts.tf`/`cloudwatch.tf`/`operators.tf`) gets the same `[0]` index added.

`default`'s plan no longer creates any box resource. The plan of a non-default workspace is unchanged.

## Consequences

**Positive:**
- The duplicate-box risk is eliminated: `default` can never attempt to create a duplicate box, because the box no longer exists in `default`'s config at all.
- Small, reviewable, same-day diff — no new root modules, no `terraform_remote_state`, no migration runbook, no apply-ordering risk.
- Directly closes #563.

**Not addressed (accepted):**
- The underlying cause of #563 (box and DNS sharing one dependency graph) remains — a deliberate `-target` destroy of the box could, in principle, still reach DNS records as graph dependents. This only fires during an intentional, rare operation (a decommission), not an accidental plan/apply. A full module split remains available as future work if that residual risk ever needs closing, but is not worth its cost today.
