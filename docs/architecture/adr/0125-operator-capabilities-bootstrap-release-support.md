# ADR-0125: Operator capabilities — separating bootstrap, release, and support

**Status:** Proposed
**Implementation:** This ADR records the target capability model; the AWS mechanism that embodies it is ADR-0126.
**Date:** 2026-06-20
**Amends:** ADR-0101 (secret-source is a detail — SSM on AWS) — 0101 designed the trust root for
the **box** (instance role + KMS, no on-disk bootstrap secret) but said nothing about the **human**
side. This ADR adds the operator-identity half. Also amends ADR-0110 by adding the
`release/` vs `custody/` SSM path split that scopes who may write which value.
**Builds on:** ADR-0083 (provider-is-a-detail → operator capabilities are provider-neutral; AWS IAM
is the first embodiment, Hetzner tokens the second), ADR-0108 (verified backups — the DR-restore
capability reads the proven repo), ADR-0111 (per-box tfstate — the Bootstrap capability owns state
access; nothing else reaches state).

## Context

ADR-0101 gave the **box** a least-privilege runtime identity: an instance role that can read
`/collective/prod/*` from SSM, decrypt with one KMS key, write pgBackRest archives under one S3
prefix, and publish to one SNS topic — nothing else. That part is genuinely tight.

The **human/operator** side needs the same treatment. Without a capability model, one
administrator credential would do everything: run `tofu apply` (bootstrap), seed and rotate every
secret (`gen-secrets.sh`, `put-parameter`), trigger releases (`DESIRED_VERSION` in SSM) and hold
the SSH key. That is one identity with full blast radius and **no audit boundary** between
"I'm shipping a release" and "I'm rebuilding the box."

More than one person will need *some* access (release, incident support) without needing *all* of
it, and ADR-0083 commits us to a second provider (Hetzner/EU) where "IAM role" doesn't exist — so
an AWS-IAM-shaped answer hard-coded now would be a rewrite later.

## Decision

### Model operators as provider-neutral *capabilities*, not as AWS roles

The durable unit is an **operator capability** — a named bundle of "what a person (or automation) is
allowed to do to an installation." Capabilities are defined provider-neutrally; each provider
implements them its own way (AWS: IAM; Hetzner: scoped API tokens). Capabilities **compose** — one
principal may hold several. This keeps the security model stable across ADR-0083's provider boundary.

### The capability set

| Capability | Can do | Must NOT do | AWS embodiment (first impl) |
|---|---|---|---|
| **Bootstrap** | Provision / change / destroy installation infra (compute, identity, KMS, storage, DNS); owns crown-jewel **secret custody** (it already owns the KMS key) | — | `tofu apply` over IAM/KMS/EC2/S3/Route53; SSM `put` + `kms:Encrypt` on `custody/*` |
| **Release** | Set `DESIRED_VERSION`; rotate **app** secrets it ships (`ANTHROPIC_API_KEY`, `GHCR_TOKEN`, `GITHUB_DEPLOY_TOKEN`) | Touch the box; read or rewrite crown-jewel secrets; change infra | SSM `put` + `kms:Encrypt` scoped to `release/*` only — ideally GitHub OIDC, no static key |
| **Support · Operate** | Shell / sudo on a running box; restart, redeploy, run the verify gate (sees decrypted secrets) | Change infra; rotate crown jewels | SSM Session Manager (audited) + on-box sudo |
| **Support · Observe** | Read box logs, container/service health, systemd status, disk/mem | Mutate anything; read `/etc/collective/env` | Read-only Session Manager session; box-side env-blind path |
| **Observe · audit** | Read infra state, `tofu plan` (drift), SSM parameter **metadata** (names/versions, not values), CloudWatch, **CloudTrail** | Mutate; decrypt secret values; shell onto the box | Read-only IAM + `tofu plan` |
| **Break-glass** | Full administrative override, MFA-gated and heavily logged, emergencies only | (kept separate so routine work never needs it) | Assume-role to an admin policy |

### Three properties that fall out, and why they matter

1. **Release never touches the box.** It writes the SSM control-plane; the box *pulls*
   `DESIRED_VERSION` via `autoupdate.sh`. The most frequently exercised capability therefore has
   **no host access and no SSH** — it can ship a version without a shell.

2. **Two-tier secrets** (amends ADR-0110). SSM is split by path so IAM can scope writes:
   - `release/*` — `ANTHROPIC_API_KEY`, `GHCR_TOKEN`, `GITHUB_DEPLOY_TOKEN`, `DESIRED_VERSION`.
     Release may `put` these.
   - `custody/*` — `COLLECTIVE_ROOT_KEY`, `COLLECTIVE_SIGNING_KEY_PEM`, `POSTGRES_PASSWORD`,
     `KEYCLOAK_ADMIN_PASSWORD`, `PGBACKREST_REPO1_CIPHER_PASS`. Bootstrap/custody only.

   A compromised release path can neither read nor rewrite the crown jewels. The box keeps a single
   read grant over the whole `/collective/prod/*` prefix, so boot is unchanged.

3. **The two read-only capabilities are kept distinct on purpose** — they are *not* one "read-only"
   role. They sit on **different planes**, are reached by **different mechanisms**, and serve
   **different, non-overlapping people**:

   - **Support · Observe** looks at the **box** (logs, containers, health) and is reached *via the
     host* (a read-only Session Manager session). Its holder is support/on-call answering "why is c1
     throwing 500s right now?"
   - **Observe · audit** looks at the **AWS account** (state, drift, resource inventory, and the
     **CloudTrail audit log**) and is reached *via the AWS API* — it never goes near the box. Its
     holder is a reviewer/auditor answering "is config drifting, who changed what, does this plan
     look safe before apply?"

   Merging them would couple box-log access with read of the account's audit trail — so you could
   not give a support tech logs without also handing them CloudTrail (reconnaissance-sensitive), nor
   give an auditor infra review without handing them box access they should not have. They **compose**
   (an incident responder simply holds both), so defining them separately costs nothing and lets the
   grant split later without re-architecting.

### Hetzner embodiment (sketch, pending its token)

Same capabilities, different primitives: Bootstrap/Release/audit map to **scoped Hetzner Cloud API
tokens** (read-write vs read-only project tokens; secret writes go to the chosen
`SECRET_SOURCE` backend, e.g. a SOPS-age path per ADR-0110's alternatives, not SSM). Support·Operate
/ Observe map to SSH-key classes (or a session-broker if one is adopted). The capability names and
their can/cannot boundaries are identical; only the table's right-hand column changes.

## Deferred — the AWS mechanism (explicit follow-on)

This ADR fixes *what* the capabilities are, not *how* a human assumes one. That second decision —
**assume-role + MFA** from a thin base identity, **IAM Identity Center (SSO)** permission sets, or
plain **IAM users/groups**, plus **GitHub OIDC** for the keyless Release path — is left open
deliberately (the capability model above is mechanism-neutral, so it does not block). It will be its
own ADR once we choose.

## Alternatives considered

- **Define AWS IAM roles directly, skip the capability abstraction.** Faster to a working credential,
  but bakes AWS-IAM shape into the security model and forces a rewrite at the Hetzner/EU boundary
  (ADR-0083). Rejected in favour of provider-neutral capabilities with AWS as the first embodiment.
- **Collapse the two read-only capabilities into one.** Simpler for a small team, but
  couples box-log access with CloudTrail/audit-trail read (see Decision §3). Rejected; they compose,
  so the bundle is available without the coupling.
- **Fold secret-custody into Bootstrap with Release holding no secret-write at all.** Tighter, but
  "configure a release" sometimes legitimately means swapping an app key (e.g. `ANTHROPIC_API_KEY`)
  without a full bootstrap identity. Chosen middle ground: Release rotates *app* secrets (`release/*`);
  crown jewels stay with Bootstrap/custody.

## Consequences

- A clear, auditable least-privilege model for **humans**, matching the rigour the box already has.
- Release becomes a narrow, box-less, ideally keyless capability — the common path stops requiring an
  admin credential or a shell.
- Crown-jewel secrets are unreachable from the release path by construction (path-scoped IAM).
- Day-to-day diagnosis (Support·Observe) never exposes decrypted secrets; secret exposure is confined
  to the deliberate, audited Support·Operate tier.
- The model survives the move to Hetzner/EU — only the per-provider embodiment changes.
- Enforcement depends on the mechanism ADR and its IAM being applied to an installation; the
  operator-roles runbook describes how.
- **Human gate (per ADR-0083/0101/0110):** every `tofu apply` / `aws` step is run by a maintainer with real
  credentials.
