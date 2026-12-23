<!-- audience: operator -->
# Operator roles & access

Who is allowed to do what to an installation, which role you need for a given task, and where each
role's access stops. This is the access model behind the task-specific runbooks
([provision](/runbooks/lifecycle/provision.md), [deploy & rollback](/runbooks/change/deploy-and-rollback.md),
[incident: disk full](/runbooks/incident/disk-full.md)) — read it once so you reach for the
*narrowest* role that does the job, not the admin credential.

The rationale (why these boundaries, why two read-only roles) lives in
[ADR-0125](/architecture/adr/0125-operator-capabilities-bootstrap-release-support.md); the AWS
mechanism that backs them is
[ADR-0126](/architecture/adr/0126-operator-capability-mechanism-aws-assume-role-mfa.md). This runbook
is the operational "how do I" view.

> **Enabling the roles.** ADR-0125 defines these roles and ADR-0126 fixes the AWS
> mechanism — **humans assume-role with MFA into one IAM role per capability** (short-lived
> sessions), **release authenticates via GitHub OIDC** (no stored key), and **support goes through
> SSM Session Manager** (audited, no open port 22). The Terraform is in
> `infra/terraform/providers/aws/operators.tf` and `oidc.tf`, and is off until the `enable_*`
> flags are set. Check which of these are applied to your installation before relying on them.
>
> **Reaching the box.** With `allowed_ssh_cidrs = []` there is no SSH ingress; the way onto the
> box is `aws ssm start-session --target <box-instance-id>`. Read the whole plan before any apply
> against a running box, and stop if it would replace the instance.

---

## The roles at a glance

Roles are **capabilities** — provider-neutral bundles. They **compose**: one person can hold several
(an incident responder typically holds both Support roles). Reach for the narrowest that finishes the
task.

| Role | Use it to… | It cannot… |
|---|---|---|
| **Bootstrap** | Stand up / change / tear down a box and its infra; rotate crown-jewel secrets | — (this is the heavy one; use it rarely) |
| **Release** | Ship a version (`DESIRED_VERSION`); rotate app secrets (Anthropic / GHCR / deploy tokens) | Touch the box; read or change crown-jewel secrets; change infra |
| **Support · Operate** | Shell onto a running box, restart a service, redeploy by hand, run the verify gate | Change infra; rotate crown jewels |
| **Support · Observe** | Read box logs (shipped to CloudWatch) + instance/disk metrics | Mutate anything; shell onto the box; read the secrets env-file |
| **Observe · audit** | Review infra state / `tofu plan` drift, resource inventory, the CloudTrail audit log | Mutate; decrypt secret values; shell onto the box |
| **Break-glass** | Emergency full override (MFA-gated, logged) | (kept separate so routine work never needs it) |

---

## Which role for which task

| You want to… | Role | How |
|---|---|---|
| Provision or rebuild a box | **Bootstrap** | [provision.md](/runbooks/lifecycle/provision.md) — `tofu apply` |
| Seed / rotate the **root key, signing PEM, DB or Keycloak password, backup cipher** | **Bootstrap** (custody) | `gen-secrets.sh` / `put-parameter` on `custody/*` |
| Cut or trigger a release | **Release** | [deploy-and-rollback.md](/runbooks/change/deploy-and-rollback.md) — tag, or set `DESIRED_VERSION` |
| Rotate the **Anthropic / GHCR / GitHub deploy** token | **Release** | `put-parameter` on `release/*` |
| Read box logs during an incident | **Support · Observe** | `aws logs tail /collective/prod/box`; [incident-disk-full.md](/runbooks/incident/disk-full.md) |
| Restart a service / redeploy by hand / run the verify gate | **Support · Operate** | shell + sudo on the box |
| Review drift before an apply, or read the audit trail | **Observe · audit** | `tofu plan`; AWS console / CloudTrail |

---

## The two read-only roles are not the same — why

This is the distinction that's easy to trip on. **Support · Observe** and **Observe · audit** are
both read-only and expose no secrets, but they look at **different things** for **different people**.
(Both now read through the AWS API — Observe reads the box's *shipped logs* from CloudWatch, so it is
genuinely box-blind; the split is *what* and *whose*, not *how*.)

| | **Support · Observe** | **Observe · audit** |
|---|---|---|
| Looks at | the **box's workload** (its logs + health) | the **AWS account** (the infra) |
| You read | box logs (shipped to CloudWatch) + instance/disk metrics | `tofu plan`/state drift, resource inventory, SSM param *names* (not values), CloudWatch, **CloudTrail** |
| Reached via | the AWS API (CloudWatch/EC2) — never the host | the AWS API — never the box |
| Typical holder | support / on-call: "why is c1 erroring *now*?" | reviewer / auditor: "is config drifting? who changed what?" |

Keep them apart because merging would let anyone who can tail logs also read the account's audit
trail (and vice versa). They **compose** — if you need both, hold both — so nothing is lost by
keeping the boundary clean.

---

## The secret split (who may write what)

Secrets live in SSM under two prefixes so write access can be scoped by role:

- **`release/*`** — app/operational secrets the **Release** role may rotate:
  `ANTHROPIC_API_KEY`, `GHCR_TOKEN`, `GITHUB_DEPLOY_TOKEN`, plus the non-secret `DESIRED_VERSION`.
- **`custody/*`** — crown jewels only **Bootstrap/custody** may touch:
  `COLLECTIVE_ROOT_KEY`, `COLLECTIVE_SIGNING_KEY_PEM`, `POSTGRES_PASSWORD`, `KEYCLOAK_ADMIN_PASSWORD`,
  `PGBACKREST_REPO1_CIPHER_PASS`.

The **box** reads the whole `/collective/prod/*` prefix at boot — the split only constrains *writers*,
not the box's read. See [secrets-setup.md](/runbooks/lifecycle/secrets-setup.md) for the full catalogue and
ADR-0110 for the out-of-band write model.

---

## Using a capability (after the Terraform is applied)

You hold a capability by **assuming its role with MFA** — never with long-lived keys. Configure one
`~/.aws/config` profile per capability over your thin base identity; the AWS CLI does the STS assume,
prompts for the MFA token, and caches the short-lived session. Role ARNs come from the
`operator_role_arns` Terraform output.

```ini
# ~/.aws/config

[profile collective-base]            # your assume-only base identity (its key can ONLY assume)
region = us-east-1

[profile collective-bootstrap]
role_arn       = arn:aws:iam::<ACCOUNT_ID>:role/collective-op-bootstrap
source_profile = collective-base
mfa_serial     = arn:aws:iam::<ACCOUNT_ID>:mfa/<your-mfa-device>
duration_seconds = 3600
region = us-east-1

# …one block each for collective-op-release-admin, -support-operate,
#   -support-observe, -observe-audit, -break-glass (same shape, different role_arn).
```

Then scope each task to the narrowest profile:

```bash
# Bootstrap — run OpenTofu (CLI prompts for your MFA token on first call, then caches the session)
AWS_PROFILE=collective-bootstrap tofu plan  -var-file=prod.tfvars -var-file=prod.local.tfvars
AWS_PROFILE=collective-bootstrap tofu apply -var-file=prod.tfvars -var-file=prod.local.tfvars

# Release — set the desired version (the box's autoupdate pulls it); rotate an app secret
AWS_PROFILE=collective-release-admin aws ssm put-parameter \
  --name /collective/prod/DESIRED_VERSION --value vX.Y.Z --type String --overwrite

# Support · Operate — interactive shell, audited, no SSH key (needs the session-manager-plugin)
AWS_PROFILE=collective-support-operate aws ssm start-session --target <box-instance-id>

# Support · Observe — read box logs from CloudWatch, no shell, no box access
AWS_PROFILE=collective-support-observe aws logs tail /collective/prod/box --follow

# Observe · audit — drift review / the audit trail, read-only
AWS_PROFILE=collective-observe-audit tofu plan -var-file=prod.tfvars -var-file=prod.local.tfvars
AWS_PROFILE=collective-observe-audit aws cloudtrail lookup-events --max-results 25
```

**Release automation (no profile, no key).** Already wired in `.github/workflows/release.yml` (the
`release` job): on a tag it assumes the OIDC role and sets `DESIRED_VERSION`, and the box's
autoupdate pulls it — see [deploy-and-rollback.md](/runbooks/change/deploy-and-rollback.md). To turn it on:
set the **`AWS_RELEASE_ROLE_ARN`** repository variable to the `release_ci_role_arn` output and create
a **`production`** environment (the OIDC trust pins it). No AWS key is stored in GitHub.

**Break-glass** is the same assume-role shape (`collective-break-glass`), used only when a narrower
role can't resolve an incident — every assume is a CloudTrail event.

## See also

- [ADR-0125](/architecture/adr/0125-operator-capabilities-bootstrap-release-support.md) — the decision and rationale
- [ADR-0110](/architecture/adr/0110-terraform-owns-secret-infra-values-out-of-band.md) — Terraform owns secret infra, values out-of-band
- [ADR-0101](/architecture/adr/0101-secret-source-is-a-detail-ssm-on-aws.md) — the box's trust root (instance role + KMS)
- [provision.md](/runbooks/lifecycle/provision.md) · [deploy-and-rollback.md](/runbooks/change/deploy-and-rollback.md) · [secrets-setup.md](/runbooks/lifecycle/secrets-setup.md)
