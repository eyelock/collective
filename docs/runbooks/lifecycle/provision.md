# Provision a box — zero to an ssh-able Docker host

How a fresh cloud account becomes a box the deploy pipeline can land on. Implements the IaC
half of [ADR-0076](/architecture/adr/0076-iac-cd-pipeline-and-portability.md) (B2 slice 2) and
[ADR-0083](/architecture/adr/0083-two-providers-jurisdiction-chooses.md) (two providers,
jurisdiction chooses).

The module is **provider-blind by contract** (`infra/terraform/modules/README.md`). This runbook
drives the **AWS** implementation — the first one. Hetzner is the second (not yet
implemented). The output of this runbook is exactly one thing: a box that accepts the deploy user
over SSH and runs `docker compose version`. Everything above that — images, the stack, TLS,
backups — is the deploy chain ([deploy-and-rollback.md](/runbooks/change/deploy-and-rollback.md)), not
this runbook.

> **Cost.** A `t3a.medium` is ~$0.034/hr (~$25/mo) + ~$3/mo for a 40 GB gp3 root + S3 storage.
> The **drill** box is a `t3.micro` for minutes — cents. A box left running bills until you
> `tofu destroy` it. There is no free tier safety net here; destroy boxes you are not using.

---

## Prerequisites (the human steps)

1. **OpenTofu** — `tofu` (≥ 1.6). The module is OpenTofu HCL (ADR-0076: open licence + native
   state encryption + native S3 lockfile). It is wire-compatible with Terraform 1.5.x for a
   `validate`/`plan` smoke if you only have `terraform` to hand, but **apply with `tofu`**.
   - macOS: `brew install opentofu`
2. **AWS CLI** + **credentials** for an account with billing live. Configure a profile or export
   `AWS_ACCESS_KEY_ID` / `AWS_SECRET_ACCESS_KEY` / `AWS_DEFAULT_REGION`. Verify non-destructively:
   ```bash
   aws sts get-caller-identity        # must return your account/arn, not an error
   ```
   The IAM principal needs: EC2 (instances, key pairs, security groups), S3 (bucket CRUD), SSM
   (read the public Ubuntu AMI parameter; create the non-secret String params; `PutParameter` for
   the secrets step), KMS (create the secrets key + alias, encrypt under it), IAM (the box role +
   policies + instance profile), SNS (the ops alerts topic), STS, and Route53 only if you enable DNS.
3. **An SSH keypair** for the deploy user (the private half is what the pipeline and you use; the
   public half goes into the module — never the private):
   ```bash
   ssh-keygen -t ed25519 -C collective-deploy -f ~/.ssh/collective_deploy
   ```

---

## Step 1 — bootstrap the state + archive buckets (once per account)

The provider root keeps its OpenTofu state in S3, but that bucket can't be created by the thing
whose state lives in it. `bootstrap/` is the loop-breaker — a tiny local-state module that creates
**two** versioned, encrypted, locked-down buckets (ADR-0111): `collective-tfstate-<account>`
(remote state, one per jurisdiction, key-per-box) and `collective-archive-<account>` (pgBackRest
archive + artifacts). They're separate so the box never has any reach to state.

```bash
cd infra/terraform/bootstrap
tofu init
tofu apply -var region=us-east-1
# -> outputs: tfstate_bucket = collective-tfstate-<ACCOUNT_ID>
#             archive_bucket = collective-archive-<ACCOUNT_ID>
```

If you'd rather not keep a second tiny state, the equivalent by hand (repeat for BOTH
`collective-tfstate-$AID` and `collective-archive-$AID`):

```bash
AID=$(aws sts get-caller-identity --query Account --output text)
for B in collective-tfstate-$AID collective-archive-$AID; do
  aws s3api create-bucket --bucket "$B" --region us-east-1
  aws s3api put-bucket-versioning  --bucket "$B" --versioning-configuration Status=Enabled
  aws s3api put-bucket-encryption  --bucket "$B" \
    --server-side-encryption-configuration '{"Rules":[{"ApplyServerSideEncryptionByDefault":{"SSEAlgorithm":"AES256"}}]}'
  aws s3api put-public-access-block --bucket "$B" \
    --public-access-block-configuration BlockPublicAcls=true,IgnorePublicAcls=true,BlockPublicPolicy=true,RestrictPublicBuckets=true
done
```

---

## Step 2 — provision the box

Each box has a `(<installation>.backend.hcl, <installation>.tfvars)` pair (for example
`prod`). The `.backend.hcl` is git-ignored, because it holds the tfstate bucket name (which carries
the account id): copy `<installation>.backend.hcl.example` and set `bucket` (ADR-0111). For a NEW box, copy the template:

```bash
cd infra/terraform/providers/aws
cp terraform.tfvars.example prod.tfvars
# edit prod.tfvars: paste your SSH PUBLIC key, set allowed_ssh_cidrs to YOUR_IP/32
#   (find it: curl -s https://checkip.amazonaws.com)
cp prod.local.tfvars.example prod.local.tfvars   # git-ignored; fill in the real values (cloud-bootstrap.md, Phase 3)

cp prod.backend.hcl.example prod.backend.hcl   # set bucket = your tfstate bucket
tofu init  -backend-config=prod.backend.hcl     # key = aws/prod/box.tfstate

tofu plan  -var-file=prod.tfvars -var-file=prod.local.tfvars   # review: 1 instance, 1 SG, 1 key pair, data lookups; no DNS unless enabled
tofu apply -var-file=prod.tfvars -var-file=prod.local.tfvars
```

Outputs you get back:

| Output | Use |
|---|---|
| `public_ip` | the box's IP — for SSH access (secrets staging, ops) |
| `ssh_command` | `ssh deploy@<ip>` — paste it |
| `bucket_name` / `bucket_endpoint` / `bucket_region` | pgBackRest archive (B6) + artifacts (state lives in the separate tfstate bucket) |
| `zone_id` / `zone_nameservers` | `null` unless `enable_dns` (domain pending) |

## Step 3 — confirm the box is ready

cloud-init installs Docker + the compose plugin, creates the `deploy` user with your key, hardens
SSH, and drops a breadcrumb when done. Give it 1–3 minutes, then:

```bash
ssh -i ~/.ssh/collective_deploy deploy@<public_ip> 'docker compose version'
# -> Docker Compose version v2.x.x   ← the contract is satisfied
```

That is the whole acceptance for this runbook: **ssh-able + `docker compose version`**. The box is
now a valid deploy target.

---

## From drill box to deploy target

The [drill](#the-drill) normally destroys its box. To keep one as the real target instead:

1. Run the drill with `--keep` (it provisions + proves, then stops without destroying):
   ```bash
   cd infra/terraform
   DRILL_INSTANCE=t3a.medium ./drill.sh aws --keep   # real size, not the micro
   ```
   (Or skip the drill and use a plain `tofu apply` from Step 2 — same box.)
2. Stage the box's secrets. On AWS the box pulls them from SSM (ADR-0101 `SECRET_SOURCE=ssm`):
   run `infra/prod/gen-secrets.sh` once (it `put-parameter`s the boot-trust values under the KMS
   key — #249/ADR-0110), set operator-supplied ones by hand (`ANTHROPIC_API_KEY`,
   `GITHUB_DEPLOY_TOKEN` — catalogue in `secrets.auto.tfvars.example`), and `deploy.sh`'s
   `fetch-secrets.sh` materialises `/etc/collective/env` on each deploy. See
   [secrets-setup.md](/runbooks/lifecycle/secrets-setup.md). (File-mode fallback: hand-place the env-file
   from [env.example](/infra/prod/env.example), `chmod 0600`.)
3. Trigger the deploy via SSM — the box's `autoupdate.sh` (systemd timer) converges each channel to
   its `DESIRED_VERSION`; there is nothing to configure in GitHub Actions. Build the images by cutting
   the tag, then point the channel at it:
   ```bash
   git push origin v0.6.0-rc.1   # release.yml builds+pushes images for the tag
   aws ssm put-parameter --region us-east-1 \
     --name "/collective/edge/DESIRED_VERSION" --value "v0.6.0-rc.1" --type String --overwrite
   ```
   Use `/collective/edge/DESIRED_VERSION` for an `-rc` (edge/c0), `/collective/prod/DESIRED_VERSION`
   for a stable tag (prod/c1+). See [channel-promotion.md](/runbooks/change/channel-promotion.md).

---

## The drill

`infra/terraform/drill.sh` is the portability / cross-provider conformance test
(ADR-0076 / ADR-0083). It stands up a **throwaway** box, waits for cloud-init, proves
`docker compose version`, prints the handoff to the full-stack drill, then **destroys** it and
**verifies zero residue** (no live instances; the bucket is intentionally retained).

```bash
cd infra/terraform
./drill.sh aws                 # apply -> wait -> prove -> destroy -> verify (smallest instance)
./drill.sh aws --keep          # apply -> prove, then STOP (box stays up — it bills)
./drill.sh aws --destroy-only  # clean up a --keep box
```

It prints a **loud cost banner**, locks SSH to your current IP, and traps interrupts to attempt
teardown so a Ctrl-C doesn't leave you billing. It refuses to run without usable AWS credentials.
A passing run is the proof the module is a valid home for a collective.

---

## DNS (optional)

The module's Route53 wiring is behind `enable_dns` and is **off by default**; the module applies
cleanly with no domain. When you have a domain:

```hcl
# prod.tfvars (the box's committed var-file)
enable_dns = true
domain     = "collective.example.com"
```

`tofu apply` then creates the hosted zone + apex/wildcard A records to the box; set the registrar's
nameservers to the `zone_nameservers` output. Caddy obtains certs once DNS resolves.

---

## Hetzner — second implementation (not yet implemented)

Hetzner is the **EU-sovereign default** (ADR-0075): AWS EU regions are US-parented under the CLOUD
Act, so an EU collective's stack belongs on Hetzner, not AWS-EU. The implementation belongs in
`infra/terraform/providers/hetzner/` — same contract, same cloud-init,
same drill (see `infra/terraform/providers/hetzner/README.md`). The one human prerequisite is a
Hetzner Cloud project + `HCLOUD_TOKEN`. Nothing in this runbook changes for Hetzner except the
provider directory and the auth env var; the box that comes out is the same shape, and the same
`./drill.sh hetzner` proves it.

---

## Teardown

> 🔴 **This can destroy every stored secret.** In the `default` workspace, a configuration applied with
> `enable_ssm = true` owns the KMS key `aws_kms_key.secrets`. `tofu destroy` schedules that key for
> deletion after 7 days. Once it is deleted, every secret stored under it is unreadable, including
> `COLLECTIVE_ROOT_KEY` and the backup cipher passphrase. Before you destroy, make sure you either
> hold escrowed copies of those values or mean to lose the data they protect. Within the 7 days the
> deletion can be cancelled (`aws kms cancel-key-deletion`, then `aws kms enable-key`).

```bash
cd infra/terraform/providers/aws
tofu destroy        # removes everything in the selected workspace's state (see above); NOT the bucket (state lives there)
```

The bucket persists by design (it holds state + the archive). To remove it too, empty it first
(`aws s3 rm s3://<bucket> --recursive`), drop the bootstrap's `prevent_destroy`, then destroy the
bootstrap — but only when you are tearing the whole account down. Verify nothing is orphaned:

```bash
aws ec2 describe-instances --region <region> \
  --filters "Name=tag:Name,Values=collective-box" \
            "Name=instance-state-name,Values=pending,running,stopping,stopped" \
  --query 'Reservations[].Instances[].InstanceId' --output text   # should be empty
```
