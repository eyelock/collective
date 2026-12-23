# ADR-0111: Many boxes from one backend — per-jurisdiction tfstate bucket, key-per-box

**Status:** Accepted
**Implementation:** Implemented (builds on #249) — the dedicated `tfstate` bucket in `bootstrap/`, the `backend.tf` + per-box `prod.backend.hcl` (now git-ignored; see Amended by), the `terraform.tfvars`→`prod.tfvars` rename, and the docs. The `bootstrap` apply that creates the bucket and the `tofu init -migrate-state` that moves state are operator steps (see "Migration", "Human gate").
**Date:** 2026-06-16
**Amended by:** [collective #977](https://github.com/eyelock/collective/issues/977) (2026-12-13): the tfstate bucket name holds the AWS account id, so it moved out of `backend.tf` into a git-ignored `<installation>.backend.hcl`, copied from a tracked `.example`. One bucket per jurisdiction and one key per box stand.
**Amends:** ADR-0103 (installation model — "the unit of deployment is an *installation*"; this gives each installation/box its own first-class state) and ADR-0083 (two providers, jurisdiction chooses — extends the per-jurisdiction principle to where *state* lives).
**Builds on:** ADR-0110 / #249 (secret values left Terraform state, so state is now infra-metadata only — which is what makes the residency call low-stakes), ADR-0076 (the S3 backend + bootstrap).

## Context

ADR-0103 made the unit of deployment an *installation* — one shared stack hosting N collectives (c0, c1, …). But an installation is not a singleton: ADR-0083 already anticipates **per-jurisdiction** installations (AWS for non-EU, Hetzner for EU-sovereign), and operationally there will be more boxes over time — a staging box, or a dedicated box for a tenant that wants isolation rather than shared multi-tenancy.

Each box is a separate Terraform state. The backend as inherited assumed a single box:

- State colocated in the **archive bucket** (`collective-archive-<account>`, which also holds the pgBackRest repo + deploy artifacts) under a flat key `aws/box.tfstate`.
- `bucket`/`key`/`region` were passed as three `-backend-config` flags at every `tofu init` — non-secret values that, like the tfvars #249 just fixed, **didn't travel** with a checkout and were pure ceremony.

Two things make this the moment to fix it: #249 removed all secret *values* from state (so state residency is now low-stakes — it's IDs/IPs/ARNs, not credentials), and the backend was about to be touched anyway.

## Decision

### One tfstate bucket per jurisdiction; the box never touches it

`bootstrap/` now creates a **dedicated** `<name>-tfstate-<account>` bucket (versioned / SSE / public-access-blocked / `prevent_destroy`), separate from the archive bucket. One such bucket per jurisdiction holds **every box's state** in that jurisdiction:

- **AWS (non-EU):** `collective-tfstate-<account>` in `us-east-1` — built now.
- **Hetzner (EU-sovereign):** a separate EU object store — **TBD when the Hetzner leg lands** ; recorded here, not built speculatively.

Separating state from the archive bucket means the box's instance role (already path-scoped to the archive backup prefix) has **zero reach to state**, and one box's backup blast-radius can never touch a sibling's state. Per ADR-0083 we keep state **in-jurisdiction** even though #249 made the residency stakes mild — EU infra metadata stays in the EU.

### Key convention: `<provider>/<installation>/box.tfstate`

Every box's state is one key in its jurisdiction's bucket. An existing single-box installation becomes `aws/prod/box.tfstate` (today's `aws/box.tfstate` + an installation segment). A future EU box is `hetzner/eu/box.tfstate`; a staging box `aws/staging/box.tfstate`.

### Keyed states, not workspaces

Many boxes are managed as **distinct state keys over one root**, not Terraform workspaces. Workspaces hide the active box behind `terraform workspace select` (the classic apply-to-the-wrong-environment hazard) and want `terraform.workspace` interpolation. Keyed states are explicit — the key and var-file *name* the box — and pair with the committed per-box config below.

### Per-box config travels; nothing auto-loads

- `backend.tf` hardcodes only the `region` (the state bucket's region). *Amended by [collective #977](https://github.com/eyelock/collective/issues/977): it originally hardcoded `bucket` too; the bucket name holds the AWS account id, so it now rides the git-ignored backend file below.*
- The per-box **`bucket`** and **`key`** live in a git-ignored `<installation>.backend.hcl` (`prod.backend.hcl` → `key = aws/prod/box.tfstate`), copied from the tracked `<installation>.backend.hcl.example`.
- The per-box non-secret vars live in a committed `<installation>.tfvars` (`prod.tfvars`). The auto-loaded `terraform.tfvars` #249 introduced is **renamed to `prod.tfvars`** and always passed with `-var-file` — an auto-loaded file would merge into *every* box.
- Each box's **secrets** live in its own SSM prefix/region (`gen-secrets.sh --prefix --region`; ADR-0110). `var.region` in the tfvars is the *box's* region and may differ from the state bucket's region.

So a box is fully described by a `(<name>.backend.hcl, <name>.tfvars, SSM prefix)` triple, all committed/non-secret except the SSM values:

```sh
tofu init  -backend-config=prod.backend.hcl
tofu apply -var-file=prod.tfvars
```

### Adding a box

Drop a `<name>.backend.hcl` (its key) + `<name>.tfvars` (its config), `gen-secrets.sh --prefix /collective/<name>`, `tofu init -backend-config=<name>.backend.hcl && tofu apply -var-file=<name>.tfvars`. No code edits.

## Migration (operator-run)

The live state moves from `s3://collective-archive-<account>/aws/box.tfstate` → `s3://collective-tfstate-<account>/aws/prod/box.tfstate`:

1. `cd infra/terraform/bootstrap && tofu apply` — creates the new `collective-tfstate-<account>` bucket (additive; the archive bucket is untouched).
2. `cd ../providers/aws && tofu init -backend-config=prod.backend.hcl -migrate-state` — OpenTofu detects the changed backend and offers to copy state to the new bucket+key. Answer yes.
3. `tofu plan -var-file=prod.tfvars` → **zero changes** (state moved, no resources touched). ✋ stop if not.

Moving the state *object* changes no infrastructure; it is low-risk as state ops go, but it touches live state, so the operator runs it.

## Alternatives considered

- **Terraform workspaces.** One `init`, switch with `workspace select` — but weak isolation and the wrong-workspace-apply hazard for prod. Rejected for prod environments (HashiCorp's own guidance steers workspaces away from strong env isolation).
- **Reuse the archive bucket (key-namespaced).** No new bucket, but archive buckets are per-box (each box backs up to its own), so "which archive bucket hosts central state" only stays clean while there's one box. Doesn't generalize; also keeps state in the bucket the box can write backups to.
- **One global tfstate bucket for all jurisdictions (incl. Hetzner) in US S3.** Simplest "one backend," and post-#249 state has no secrets — but it puts EU infra metadata in US S3, against ADR-0083's sovereignty posture. Rejected in favour of per-jurisdiction.
- **Terragrunt / a `live/<box>/` generator.** DRY multi-env tooling, but a new dependency and indirection for a handful of boxes. The committed-file-per-box convention is enough.

## Consequences

- Many boxes are managed from one backend **per jurisdiction**; adding one is a backend file (git-ignored, from the tracked `.example`) + a tfvars file + a secrets prefix, no code change.
- `tofu init` drops to one self-describing flag (`-backend-config=prod.backend.hcl`); the account/region ceremony is gone and what remains travels with the checkout.
- The box has **no** reach to Terraform state (state lives in a bucket its IAM never names).
- `terraform.tfvars` (auto-loaded, from #249) becomes `prod.tfvars` (explicit `-var-file`) — a small adjustment so config can't bleed across boxes.
- The Hetzner/EU state store is an explicit TBD; the EU box can't be provisioned until it (and ADR-0104's multi-realm gate) are in place.
- **Human gate (per ADR-0083/0110):** the `bootstrap` apply (new bucket) and the `tofu init -migrate-state` need AWS credentials and are run by the operator.
