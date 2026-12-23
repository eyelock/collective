# ADR-0126: Operator capability mechanism on AWS — assume-role + MFA, GitHub OIDC for release

**Status:** Proposed
**Implementation:** Terraform in `infra/terraform/providers/aws/` (operator roles, GitHub OIDC provider and release role) and `.github/workflows/release.yml`. Applying it needs AWS and GitHub admin credentials.
**Date:** 2026-06-20
**Resolves:** the deferred AWS-mechanism decision in ADR-0125 ("Deferred — the AWS mechanism").
**Builds on:** ADR-0125 (the provider-neutral capability model this embodies), ADR-0083
(provider-is-a-detail — this is the **AWS** embodiment; Hetzner gets its own when that leg lands),
ADR-0101/0110/0111 (the box instance role, the `release/`/`custody/` secret split, and the per-box
state this plane operates over).

## Context

ADR-0125 defined operator capabilities (Bootstrap, Release, Support·Operate, Support·Observe,
Observe·audit, Break-glass) provider-neutrally and deliberately left open *how* a human or the CI
pipeline assumes one on AWS. Three mechanisms were weighed:

- **IAM users + groups** — simplest and fully declarative, but reintroduces **long-lived access
  keys** for humans and makes CLI MFA clunky.
- **Assume-role + MFA** — a thin base identity assumes capability roles gated on MFA, yielding
  short-lived sessions; every core win at the lowest setup, fully in OpenTofu.
- **IAM Identity Center (SSO)** — the AWS-recommended end state (permission sets = capabilities, no
  user keys, central lifecycle), but requires AWS Organizations + ideally an external IdP — more
  click-ops and overhead than a single-account, small installation needs.

## Decision

**Humans use assume-role + MFA; the release pipeline uses GitHub OIDC; support access goes through
SSM Session Manager.** Identity Center is the named future graduation, not a throwaway-avoidance.

### 1. Human identity plane — thin base identity → MFA-gated capability roles

- Each operator has a **thin base identity** whose only privilege is `sts:AssumeRole` (plus
  self-management of their own MFA device and credentials). It can touch nothing directly. The
  base identities are few and hand-managed — an
  acknowledged limitation that Identity Center removes when scale arrives (§4).
- One **IAM role per ADR-0125 capability**: `op-bootstrap`, `op-release-admin`, `op-support-operate`,
  `op-support-observe`, `op-observe-audit`, `op-break-glass`. Each role's **permission policy** is
  that capability's can/cannot from ADR-0125 (e.g. `op-release-admin` = `ssm:PutParameter` on
  `release/*` + `kms:Encrypt`, nothing on `custody/*` or the box).
- Each role's **trust policy** admits the base identities **only with MFA**, with a bounded session:

  ```hcl
  assume_role_policy = jsonencode({
    Statement = [{
      Effect    = "Allow"
      Principal = { AWS = local.operator_base_principals }
      Action    = "sts:AssumeRole"
      Condition = { Bool = { "aws:MultiFactorAuthPresent" = "true" } }
    }]
  })
  # plus max_session_duration (e.g. 3600s; longer for bootstrap if a long apply needs it)
  ```

- Operators wire `~/.aws/config` profiles (`role_arn` + `source_profile` + `mfa_serial`) so the CLI
  performs the STS assume, prompts for the MFA token, and caches the session transparently.
  OpenTofu runs under an assumed `op-bootstrap` session. Day-to-day posture is therefore
  **least-privilege by default** — you hold a dangerous capability only for the session you assume it.

### 2. Release automation plane — GitHub OIDC, no stored key

- An IAM **OIDC identity provider** for `token.actions.githubusercontent.com`.
- A dedicated `op-release-ci` role whose trust policy pins `aud = sts.amazonaws.com` and `sub` to the
  repo **and** the release ref/environment (e.g. `repo:eyelock/collective:environment:production`),
  so only the release workflow on the intended ref can assume it.
- Its permission policy = `ssm:PutParameter` on the release params + `kms:Encrypt` on the secrets
  key — and nothing else. It matches ADR-0125's Release boundary exactly: it cannot read or write
  `custody/*`, cannot reach the box, cannot change infra. **No AWS key is ever stored in GitHub** —
  the workflow exchanges its OIDC token for short-lived STS credentials per run.
- **Trigger model (SSM-pull).** `.github/workflows/release.yml` implements this: on a tag it assumes
  `op-release-ci` and sets `DESIRED_VERSION` in SSM; the box's autoupdate timer pulls that tag and
  runs `deploy.sh`. The job declares a `production` GitHub environment and the role's trust pins
  `…:environment:production` (the default `github_release_subjects`) — one pin that covers both
  tag-push and manual dispatch, and a free deploy-approval gate via the environment's protection
  rules. This **retires the prior ssh-push deploy job** (no `DEPLOY_SSH_KEY` / `DEPLOY_HOST`); the
  one tradeoff is that the workflow reports the version *set*, not the deploy *landed* — the box
  deploys asynchronously, watched via CloudWatch/autoupdate logs.

### 3. Support access path — SSM Session Manager, not raw SSH

- Support·Operate and Support·Observe are delivered through **SSM Session Manager**, so port 22 can
  close, every session is IAM-gated and **CloudTrail-logged**, and there is no shared SSH key to
  hold. Observe is granted a **read-only** session document (logs/health, no interactive mutation);
  Operate gets an interactive shell.
- This requires the **box instance role** to gain the SSM-managed-instance permissions — a box-side
  change owned by this ADR (it composes with, and does not weaken, the ADR-0101 boot-trust grant).
  Raw SSH may remain as a break-glass fallback behind a tightened security group.

### 3a. Implementation note — the release boundary is name-scoped, not path-moved

ADR-0125 framed the release/custody split as an SSM **path** split (`release/*` vs
`custody/*`). The shipped Terraform instead scopes the release roles' `ssm:PutParameter` to the
**four release parameters by explicit ARN** at their current flat names
(`DESIRED_VERSION`, `ANTHROPIC_API_KEY`, `GHCR_TOKEN`, `GITHUB_DEPLOY_TOKEN`). This yields the
**identical least-privilege boundary** — release can write only those four and nothing under
custody — **without migrating live secrets to new paths or changing the box boot shim**
(`fetch-secrets.sh` would otherwise need `--recursive` + sub-prefix flattening, a boot-path change
with real outage risk for no security gain). The KMS grant is **encrypt-only**, so release can write
a new SecureString value but read none back. A future physical `release/*` sub-prefix migration
remains available purely as a simplification (a prefix grant instead of an ARN list); it is not
required for the boundary.

### 4. Forward path to Identity Center (why this is not a throwaway)

The capability **roles** are the durable artifact. If/when IAM Identity Center is adopted (an external IdP or a second account), its **permission sets reference the same policies**
and the base-identity users retire — no role is redefined and no boundary moves. Choosing assume-role
now buys the security wins immediately without pre-building Organizations/IdP scaffolding, and leaves
a clean, additive upgrade — consistent with "consolidate foundations, don't build on a shortcut."

### 5. KMS key policy

- The secrets KMS key policy must allow `kms:Encrypt` for `op-release-ci`, `op-release-admin`, and
  `op-bootstrap`; `kms:Decrypt` stays with the box instance role (unchanged from ADR-0101).

## Alternatives considered

- **IAM Identity Center now.** The recommended end state, but Organizations + (for real value) an
  external IdP is more setup than a single-account, small installation returns. Deferred to
  a graduation that this design makes additive (§4). Revisit as the operator team or account count grows, or with
  an IdP we choose to lean on.
- **IAM users + groups.** Lowest ceremony, but long-lived keys for humans is the exact posture this
  whole effort removes. Rejected.
- **Raw SSH for support instead of Session Manager.** Keeps a shared key and an open port 22 with no
  per-session audit. Rejected in favour of Session Manager; SSH kept only as a tightened fallback.

## Consequences

- Human access is **short-lived and MFA-gated**; no human holds a long-lived key (the base identity's
  key can only assume — and even that retires under Identity Center later).
- Release is **keyless** (OIDC), **boxless**, and **crown-jewel-blind** by policy.
- Port 22 can close; every support session is IAM-gated and audited via Session Manager + CloudTrail.
- Break-glass is a distinct, MFA-gated, fully-logged role — routine work never needs it.
- One-time per-operator laptop profile setup (`role_arn`/`mfa_serial`); documented in
  `runbooks/operator-roles.md`.
- **Human gate (per ADR-0083/0101/0110/0125):** applying to production is a manual operator step: the `tofu apply`, the GitHub OIDC provider and the repo `production` environment need real credentials.
