# Bootstrap — the state-bucket chicken-and-egg

The `providers/<name>/` roots keep their OpenTofu state in an S3 bucket
(`backend.tf`). But that bucket can't be created by the thing whose state lives
inside it. This directory breaks the loop: it is a **tiny, local-state** root
module whose only job is to create the buckets, **once per account**, before the
first `tofu init` of a provider root.

It creates **two** buckets (ADR-0111), both versioned / SSE / public-access
blocked / `prevent_destroy`:

- **`<name>-archive-<account>`** — the **pgBackRest archive** (B6) + **deploy
  artifacts**. `providers/aws` references it as a data source. The box's IAM is
  path-scoped to this bucket's backup prefix only.
- **`<name>-tfstate-<account>`** — the **remote OpenTofu state**, one bucket per
  jurisdiction holding *every* box's state keyed `<provider>/<installation>/box.tfstate`
  (e.g. `aws/prod/box.tfstate`). Kept SEPARATE from the archive bucket so the box
  has no reach to state and one box's backups can't touch a sibling's state.

Both names are deterministic, so the two roots never collide on the global name.

## Run it once

```bash
cd infra/terraform/bootstrap
tofu init                       # local state — no backend, by design
tofu apply -var region=us-east-1
# note the outputs:
#   archive_bucket = collective-archive-123456789012
#   tfstate_bucket = collective-tfstate-123456789012
```

Both buckets are versioned, SSE-encrypted, public-access-blocked, and carry
`prevent_destroy` so a stray `tofu destroy` can't take out everyone's state.

Bootstrap's own state is a local `terraform.tfstate` file here. It is small and
rarely changes; keep it (it's gitignored) or, if you prefer, re-import the bucket
later. Losing it does **not** lose the bucket — the bucket persists in AWS; you'd
just `tofu import` it back if you ever needed to manage it from here again.

## Then point the provider root at it

`providers/aws/backend.tf` hardcodes only the region; the tfstate bucket name
(it holds the account id) and the per-box key ride a git-ignored
`<installation>.backend.hcl`, copied from `<installation>.backend.hcl.example`
and filled in from the `tfstate_bucket` output (ADR-0111):

```bash
cd ../providers/aws
cp prod.backend.hcl.example prod.backend.hcl   # set bucket = the tfstate_bucket output
tofu init -backend-config=prod.backend.hcl     # key = aws/prod/box.tfstate
```

From here on, `providers/aws` state is remote + locked (native S3 lockfile) +
encrypted at rest. Each additional box has its own `<installation>.backend.hcl`
(+ `<installation>.tfvars`) and its own state key in the same bucket.

> **Migrating an existing single-box state** (`aws/box.tfstate` in the archive
> bucket → `aws/prod/box.tfstate` in the new tfstate bucket): after `bootstrap`
> creates the tfstate bucket, run
> `tofu init -backend-config=prod.backend.hcl -migrate-state` and accept the copy.
> It moves the state object only — zero resource changes; verify with a
> `tofu plan -var-file=prod.tfvars -var-file=prod.local.tfvars` that shows nothing to do.

## Why not just `aws s3 mb`?

A one-line `aws s3 mb` would also work and is the simplest possible bootstrap.
This module exists because the bucket needs versioning + encryption + the
public-access-block + `prevent_destroy` — five settings that are easy to forget
by hand and worth having declared. If you'd rather not keep a second tiny state,
the equivalent CLI is in `docs/runbooks/lifecycle/provision.md`.
