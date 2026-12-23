<!-- audience: operator -->
# AWS cost reduction — Graviton cutover, S3 lifecycle, Savings Plan

Ways to lower the AWS cost of a single-box installation (#435) **without changing topology** — same single-box, shared multi-tenant
install (ADR-0111 is jurisdiction/isolation, not a scaling knob; see
[Rejected: multi-small-instance split](#rejected-multi-small-instance-split) below). The baseline is
one `t3a.large` + EBS + Route53 + SNS + a trickle of S3.

Three independent levers, each gated differently:

| Lever | Saves | Gate |
|---|---|---|
| Graviton (`t4g.large`) | a large share of EC2 on-demand cost | Needs multi-arch images published first (this doc, step 1) |
| Compute Savings Plan | ~40% more on top of Graviton pricing | Purchase — a real spend commitment, operator-only |
| S3 lifecycle rules | Small (bytes are already cheap) but was pure waste — no expiry existed | None — safe to apply any time |

---

## 1. linux/arm64 release images (prerequisite)

`.github/workflows/release.yml`'s `build-push` job builds every matrix image for
`linux/amd64,linux/arm64` (`docker/build-push-action`'s `platforms:` input), with
`docker/setup-qemu-action` added ahead of `setup-buildx-action` so the arm64 leg can run on the
`ubuntu-latest` (amd64) runner.

- **Go images** (gateway, registry, logger, meter, notifier, web, migrate, rewrap-root-key,
  provision-partner, demo-seed) cross-compile natively: `FROM --platform=$BUILDPLATFORM golang:1.26
  AS build` + `ARG TARGETARCH` + `GOARCH=${TARGETARCH}` in the build stage. This runs the Go
  toolchain on the runner's own arch (fast) and only cross-compiles the output binary — no QEMU
  emulation of the compiler itself. The runtime stage (`gcr.io/distroless/static-debian12:nonroot`)
  is NOT platform-pinned, so buildx resolves it to the matching arch automatically per leg.
- **Node images** (concierge, collective-mcp) and the **Python image** (security-scanner) and the
  **custom postgres image** build under QEMU emulation for the arm64 leg — no Dockerfile changes
  needed, because pnpm/pip must resolve native-module binaries for the *target* arch, which only
  happens if the whole build (not just cross-compiled Go output) runs under that arch. All base
  images (`node:24-slim`, `python:3.12-slim`, `postgres:16`, `gcr.io/distroless/static-debian12`)
  already publish official arm64 manifests.
- Check a Dockerfile locally with `docker buildx build --platform linux/arm64 -f <dockerfile> -t test:local .`.

**Nothing to configure** — every release tag built by this workflow publishes both archs. Verify the
tag you mean to depend on (step 2 requires this):

```bash
docker manifest inspect ghcr.io/eyelock/collective-gateway:<tag> | jq '.manifests[].platform'
# expect both linux/amd64 and linux/arm64 entries
```

---

## 2. `t4g.large` Graviton cutover (applied by an operator)

`infra/terraform/providers/aws/prod.tfvars` declares the Graviton shape:

```hcl
instance_size = "t4g.large"
instance_arch = "arm64"
```

The `instance_arch` variable (`variables.tf`) drives the Ubuntu AMI lookup
(`main.tf`, `data.aws_ssm_parameter.ubuntu_lts` — the SSM path has an arch segment,
`.../current/${var.instance_arch}/hvm/...`). Changing
`instance_size` to a Graviton family **without** also flipping `instance_arch` would resolve an
amd64 AMI onto ARM hardware and the instance would fail to boot — the two are now coupled by this
variable so `tofu plan` can't drift them apart silently.

On a box still running amd64, `tofu apply -var-file=prod.tfvars -var-file=prod.local.tfvars` would:

1. Replace `aws_instance.box` (new instance family always forces replacement; the AMI change and
   `user_data_replace_on_change = true` would force it anyway).
2. Boot the new box on arm64 hardware trying to pull whatever image tag `DESIRED_VERSION` names —
   if that tag was not published for arm64, the box
   gets an amd64-only manifest and every container fails to start.

### Do NOT apply until

- [ ] The release tag to deploy has a multi-arch manifest (verify per the `docker manifest inspect`
      command above).
- [ ] `DESIRED_VERSION` in SSM (`/collective/prod/DESIRED_VERSION`) is set (or about to be set) to
      that multi-arch tag.
- [ ] The cutover window is agreed — this replaces the box (new public IP unless DNS
      already tracks it via the Terraform-managed Route53 records, which it does; a few minutes of
      downtime while cloud-init reprovisions the new instance).
- [ ] The box currently has **no data that only lives on it** — check
      `docs/runbooks/lifecycle/multi-tenant-rollout.md`'s persistent-volume note: if
      `persistent_data_volume_gb`/`subnet_id` are set for your installation, Postgres data
      lives on the **persistent EBS volume**, which re-attaches to the replacement instance in the
      same AZ — so a normal cutover does NOT lose data. Confirm the volume is healthy
      (`aws ec2 describe-volumes`) before proceeding regardless.

### Operator cutover sequence

```bash
cd infra/terraform/providers/aws
tofu init -backend-config=prod.backend.hcl
tofu plan -var-file=prod.tfvars -var-file=prod.local.tfvars
# Expect: aws_instance.box forces replacement (instance_type + ami changed).
#         aws_ebs_volume.data / aws_volume_attachment.data should show NO changes
#         (the persistent volume is addressed independently of the instance) —
#         if the plan shows the data volume being replaced too, STOP, do not apply.
# Review the full plan with the maintainer. Only then:
tofu apply -var-file=prod.tfvars -var-file=prod.local.tfvars
```

After apply: the box comes up with `render-config.sh`/`deploy.sh`'s normal self-heal path (no
manual config needed — cloud-init re-derives everything). Confirm health:

```bash
curl -sf https://<domain>/health
ssh deploy@<box-ip> "sudo /opt/collective/provision-verify.sh"
```

### Rollback

Same shape as any other Terraform-driven replacement — there is no in-place "go back":

```bash
git checkout <prior-commit> -- infra/terraform/providers/aws/prod.tfvars infra/terraform/providers/aws/variables.tf infra/terraform/providers/aws/main.tf
tofu plan -var-file=prod.tfvars -var-file=prod.local.tfvars   # confirm it reverts to t3a.large/amd64 cleanly
tofu apply -var-file=prod.tfvars -var-file=prod.local.tfvars  # replaces the box back to t3a.large
```

The persistent EBS data volume survives either direction (it's addressed by `subnet_id`/AZ, not by
instance family) — Postgres/Keycloak/Caddy state is not at risk in the rollback either.

---

## 3. S3 lifecycle rules (committed, safe to apply any time)

Neither `collective-archive-<account>` nor `collective-tfstate-<account>` (both versioned since
`infra/terraform/bootstrap/main.tf` created them) expires old object versions without a lifecycle
rule. The rules are set in `infra/terraform/bootstrap/main.tf`:

- `noncurrent_version_expiration { noncurrent_days = 90 }` — 90 days of "undo an overwrite" cover,
  then the old version is deleted. (pgBackRest's own retention — `PGBACKREST_REPO1_RETENTION_FULL`
  — governs which *backups* exist; this only cleans up S3's side-effect noncurrent copies of
  whatever the repo already decided to overwrite/prune.)
- `abort_incomplete_multipart_upload { days_after_initiation = 7 }` — an interrupted large upload
  (a restore artifact push that died mid-transfer) stops being billed after a week instead of
  sitting there forever.

This has no dependency on the Graviton cutover and is **low-risk** (purely additive lifecycle
config on existing buckets, doesn't touch `aws_s3_bucket`/versioning/encryption/public-access-block
resources already in state). Operator sequence:

```bash
cd infra/terraform/bootstrap
tofu init -input=false -backend=false   # local state: run where bootstrap's state
                                         # file for this account lives
tofu plan
# Expect exactly two new resources:
#   aws_s3_bucket_lifecycle_configuration.state
#   aws_s3_bucket_lifecycle_configuration.tfstate
# No destroy/replace anywhere. Only then:
tofu apply
```

---

## 4. Compute Savings Plan (DOCUMENT ONLY — real spend, purchase is operator-only)

A 1-year, No-Upfront **Compute Savings Plan** sized to the box's steady-state compute commits to
$X/hr of compute regardless of instance family/region/OS, in exchange for a lower effective rate
than on-demand — a discount against on-demand for 1-year No-Upfront (bigger for 1-year
All-Upfront or 3-year terms, which trade more cash today for a deeper discount). Layered on top of
the Graviton cutover (t4g.large is already cheaper on-demand than t3a.large for the same vCPU/
RAM), the combination is what brings the bill down:

```
t3a.large on-demand           (baseline; the EC2 portion is the dominant cost)
  → t4g.large on-demand       (Graviton on-demand rate, same headroom)
  → t4g.large + Savings Plan  (a further reduction off the Graviton rate)
```

(EBS/Route53/SNS/S3/data-transfer are the remainder of the baseline and are largely
unaffected by either lever — the box's compute is where the money is.)

**Compute Savings Plans are NOT instance-family-locked** (unlike EC2 Instance Savings Plans) — the
commitment applies to compute usage measured in $/hr regardless of instance type, family, OS, or
region, so purchasing one is safe even before/without the Graviton cutover, and keeps applying if
the box's family ever changes again.

### Operator purchase runbook

1. Confirm actual usage first — `aws ce get-savings-plans-purchase-recommendation
   --savings-plans-type COMPUTE_SP --term-in-years ONE_YEAR --payment-option NO_UPFRONT
   --lookback-period-in-days SIXTY_DAYS` (needs ≥30 days of billing history to be meaningful; a
   fresh box won't get a useful recommendation yet).
2. Cross-check the recommended hourly commitment against the box's actual, steady on-demand spend
   (Cost Explorer → EC2 → this box) — don't commit above steady-state usage; an idle box wastes
   the commitment just as much as an over-provisioned one.
3. Purchase via Console (Billing → Savings Plans → Purchase Savings Plans) or
   `aws savingsplans create-savings-plan --savings-plan-offering-id <id> --commitment <hourly-$>` —
   **this is a real financial commitment**, not reversible like a Terraform apply. The maintainer signs off
   on the term/payment-option/commitment amount before purchase.
4. No Terraform/code changes accompany this — Savings Plans are a billing-account-level construct,
   not a resource attached to the instance.

---

## Rejected: multi-small-instance split

Splitting the single `t3a.large`/`t4g.large` box into several smaller instances (e.g. per-service
or per-jurisdiction) was analyzed and **rejected** for cost:

- Multiple instances each need their own EBS root volume, security group, and (if isolated
  further) NAT/networking — none of which is free, and the fixed per-instance overhead (base EBS
  gp3 minimum, instance-hour rounding) doesn't shrink linearly with instance size.
- A single box is sized with headroom for all six services + Postgres + Keycloak within a
  `t4g.large`'s 2 vCPU/8 GiB.
  Splitting adds coordination overhead (service-to-service now crosses instance/network boundaries
  instead of localhost) for no capacity relief.
- **ADR-0111** (multi-box backend, S3 tfstate keyed per `<provider>/<installation>`) exists for
  **jurisdiction/isolation** — one full stack per compliance boundary (a customer that needs
  region-pinned or air-gapped data) — not for horizontally scaling a single jurisdiction's compute.
  Conflating the two would mean paying jurisdiction-isolation's overhead (a full duplicate stack)
  just to get scaling, which is the expensive way to get more capacity.
- Vertical headroom (a bigger instance) or the Savings Plan (cheaper $/hr on the existing single
  instance) both scale cost with actual usage; a multi-instance split scales cost with the number
  of splits regardless of usage.

Scaling **within** a jurisdiction (if the single box ever becomes genuinely capacity-constrained)
is out of scope here: this document covers the same topology at a lower cost.

---

## 5. Abstraction gate: AWS stays in infra/deploy

Alongside the cost levers, a CI gate (`make check-aws-abstraction`,
`tools/aws-abstraction-check.sh`, wired into `.github/workflows/ci.yml`'s `abstraction-check` job
and the `All Clear` aggregate) fails if the AWS SDK (`github.com/aws/aws-sdk-go[-v2]` in Go,
`aws-sdk`/`@aws-sdk/*` in Node) is imported anywhere in `services/`, `libs/`, `adapters/`, or
`domain/`. Today's only AWS-adjacent code in that scope
(`services/registry/store_s3.go`, ADR-0079) is a deliberately hand-rolled SigV4 signer, not the
vendor SDK — chosen so a partner's S3-compatible bucket (MinIO, Hetzner, Backblaze B2, or real AWS)
all work through the same code path. This gate locks that choice in: it's what keeps every lever
in this document (Graviton, Savings Plans, someday a different cloud entirely) a pure infra/deploy
concern that never touches application code.

---

## Summary — what each lever asks of the operator

| Item | Operator action |
|---|---|
| Multi-arch release images | None — published with each release tag |
| `check-aws-abstraction` CI gate | None — runs in CI |
| S3 lifecycle rules | Run `tofu apply` in `infra/terraform/bootstrap/` (low-risk, step 3) |
| `t4g.large`/`instance_arch=arm64` | Apply once the release tag to deploy is multi-arch (step 2) |
| Compute Savings Plan | Purchase, if wanted (step 4) |
| Multi-small-instance split | None — rejected, see the analysis above |
