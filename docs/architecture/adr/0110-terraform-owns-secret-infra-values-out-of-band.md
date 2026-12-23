# ADR-0110: Terraform owns secret *infrastructure*, not secret *values* — values are written out-of-band to SSM

**Status:** Accepted
**Implementation:** Code landed in #249 (the `removed` blocks, the var/resource/check removals, the committed `terraform.tfvars`, the `.gitignore` change, the rewritten `gen-secrets.sh`, the put-parameter catalogue). The state-migration `tofu apply` and any `put-parameter` are operator steps (see "Migration", "Human gate").
**Date:** 2026-06-16
**Amends:** ADR-0101 (secret-source is a detail — SSM on AWS) — specifically its "parameter values are seeded by `sensitive` Tofu variables via `TF_VAR_*` / a gitignored `secrets.auto.tfvars`, and `.gitignore` excludes `*.tfvars`" mechanism. The env-file interface, `SECRET_SOURCE` switch, IAM-role-+-KMS boot trust, and the re-wrap rotation tool are all unchanged.
**Builds on:** ADR-0076 (IaC/CD + env-file interface), ADR-0083 (provider-is-a-detail), ADR-0108 (verified backups — the pgBackRest cipher already used the out-of-band pattern this generalizes).

## Context

ADR-0101 made each boot-trust secret a `var`-driven `aws_ssm_parameter`:

```hcl
resource "aws_ssm_parameter" "collective_root_key" {
  count = var.enable_ssm && var.collective_root_key != null ? 1 : 0
  value = var.collective_root_key
  ...
}
```

The values were supplied through a **gitignored** `secrets.auto.tfvars` (and `.gitignore` blanket-ignored `*.tfvars`, so the non-secret `terraform.tfvars` was ignored too). This arrangement has two compounding failure modes:

1. **Gitignored files don't travel with `git worktree add`.** Every new worktree starts without `terraform.tfvars` *or* `secrets.auto.tfvars`, so both are easily lost. `tofu plan` then prompts for `region`/`ssh_public_key` — and worse:
2. **A missing var file makes `apply` destructive.** With the secret vars empty, each `count` collapses to `0`. Because the params already exist in **state**, the plan proposes to **DELETE the live SSM secrets** (including 🔴 `COLLECTIVE_ROOT_KEY`). The fragile local mirror became a foot-gun: lose the file and `apply` doesn't just fail, it deletes.

`aws_ssm_parameter.desired_version` has the same shape: it is `var`-driven, but the release process updates `DESIRED_VERSION` out-of-band via `put-parameter`, so an `apply` would reset it to a stale `var.desired_version` (default `""`) and undo a release.

Terraform **state** (S3) and the **SSM parameters** are the real source of truth; the tfvars are only a brittle re-statement of values that already live in SSM.

## Decision

### Split ownership: Terraform owns the *infrastructure*, SSM owns the *values*

- **Terraform owns secret infrastructure** — the customer-managed KMS key + alias, the box's instance role/profile, and the prefix-/key-scoped IAM grant. Unchanged.
- **SSM owns secret/operator *contents*, written out-of-band** with `aws ssm put-parameter` under that KMS key. Terraform no longer supplies these values, so no `count` can collapse and delete them. This is exactly the pattern ADR-0108 already used for the pgBackRest cipher (null var + put-parameter) — generalized to every boot-trust secret.
- **Non-secret config is committed.** `terraform.tfvars` (region, domain, sizing, SSH **public** key, backup prefix, alert email — none secret) is now tracked, so it travels with every checkout/worktree. `.gitignore` ignores only `*.auto.tfvars`.

### The 14 decoupled params

These were `var`-driven `aws_ssm_parameter` resources; their `resource` + `variable` blocks are deleted and each is dropped from state with a `removed { … lifecycle { destroy = false } }` block (`infra/terraform/providers/aws/removed.tf`), leaving the SSM value untouched:

`COLLECTIVE_ROOT_KEY`, `COLLECTIVE_ROOT_KEY_NEW`, `COLLECTIVE_SIGNING_KEY_PEM`, `POSTGRES_PASSWORD`, `KEYCLOAK_ADMIN_PASSWORD`, `ANTHROPIC_API_KEY`, `DEMO_{KAI,NOOR,SAM,PRIYA,MARCUS,JO}_PASSWORD`, `GITHUB_DEPLOY_TOKEN`, `DESIRED_VERSION`.

The 6 demo-persona passwords were not in #249's original table (they postdate it, from #230) but have the identical fragile shape, so they are decoupled with the rest. The `check "ssm_needs_boot_secrets"` block is removed — there are no boot-secret vars left to assert on.

### What Terraform still owns

`aws_ssm_parameter.alert_topic_arn` and `.backup_config` (for_each) are **derived from infrastructure**, not a secret file — kept. `aws_ssm_parameter.pgbackrest_cipher_pass` stays as a **dormant null-gated escape hatch**: by default its var is null so Terraform doesn't manage it (you put-parameter the value), but it remains available for an operator who prefers the var. The remaining `variable "pgbackrest_cipher_pass"` is the only sensitive var left.

### Operational shape

- `infra/prod/gen-secrets.sh` no longer writes a tfvars file — it generates the boot-trust secrets and `put-parameter`s them straight into SSM under the KMS key (run once, *after* `tofu apply` creates the key). It also now writes `PGBACKREST_REPO1_CIPHER_PASS` to SSM (correcting a stale "not in SSM" claim).
- `secrets.auto.tfvars.example` is reframed as the **put-parameter catalogue**: the exact command per secret, for rotation / by-hand bootstrap.
- `DESIRED_VERSION` is owned solely by the release process (collective-release skill).

### Migration (ordered; never proceed past a bad plan)

1. Finalize `terraform.tfvars` — match each VERIFY value to the live box; drive `tofu plan` to **zero changes on existing infra**. ✋ stop on any destroy/replace.
2. With the `removed` blocks present, `tofu plan` must show **only "N removed from state (not destroyed)"** — zero destroys, zero infra changes. ✋ stop otherwise.
3. `tofu apply`. Confirm the SSM params still exist (`aws ssm get-parameters-by-path --path /collective/prod`) and the box is unaffected.
4. Commit `terraform.tfvars` + the `.gitignore`/docs changes.

## Alternatives considered

- **`lifecycle { ignore_changes = [value] }` on the var-driven resources.** Stops drift-deletes of the *value*, but the resource still vanishes (and proposes destroy) when `count`→0 on a missing file. Treats the symptom, keeps the foot-gun.
- **Commit encrypted secrets (SOPS-age) so they travel.** Solves "travels with the checkout" but reintroduces a decrypt key on the box — the on-disk bootstrap secret ADR-0101's IAM-role design deliberately removed. Still a strong future `SECRET_SOURCE=sops` candidate for Hetzner; not the AWS answer.
- **AWS Secrets Manager.** Same rejection as ADR-0101: per-secret cost + heavier API than the boot-trust handful needs; SSM SecureString + customer KMS already gives encryption-at-rest, IAM scoping, and versioning.
- **Leave the 6 demo passwords var-driven (do only #249's 8).** Smaller diff, but leaves six params with the identical delete-trap and keeps `gen-secrets.sh` half-tfvars. Rejected — fixes the class, not the instances.

## Consequences

- `tofu plan/apply` runs from **any checkout** with no local secret files; the missing-tfvars-deletes-live-secrets trap is gone for the whole boot-trust set.
- No sensitive local file is required. `secrets.auto.tfvars` is optional (the cipher escape hatch only) and otherwise absent.
- The release process and Terraform no longer fight over `DESIRED_VERSION`.
- One residual care item: the `pgbackrest_cipher_pass` escape-hatch var, if ever set *and* also put-parameter'd, would clash on the same SSM name — documented in the catalogue.
- Dev (`make dev`) is unaffected — it never used SSM (docker-compose env, `SECRET_SOURCE=file`).
- **Human gate (per ADR-0083/0101):** the state-migration `apply` and any `put-parameter` need real AWS credentials and are manual operator steps.
