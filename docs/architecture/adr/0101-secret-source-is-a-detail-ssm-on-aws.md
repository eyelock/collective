# ADR-0101: Secret-source is a detail — SSM Parameter Store is the AWS implementation; env-file stays the universal interface

**Status:** Accepted
**Implementation:** Implemented — the OpenTofu SSM/KMS/IAM resources (`infra/terraform/providers/aws/secrets.tf`), the boot shim (`infra/prod/fetch-secrets.sh`), the deploy-script wiring, and the root-key rotation tool (`tools/rewrap-root-key`) landed in #204; cloud-init installs the AWS CLI for `SECRET_SOURCE=ssm` (#211/#213).
**Date:** 2026-06-08
**Builds on:** ADR-0075 (cloud target), ADR-0076 (IaC/CD + the env-file interface), ADR-0083 (provider-is-a-detail, two providers), ADR-0062 (per-workspace keys), ADR-0071 (call-token sole auth — `INTERNAL_SERVICE_TOKEN` removal)
**Refines:** ADR-0075 / ADR-0076's *env-file-only* secrets posture — supersedes the narrow claim that the env-file is the whole secrets story; it remains the universal *interface*, but how the file is populated is now a swappable source.

## Context

Phase 5's B1 is "secrets". A scope correction up front: the **credential class** of
secrets — Slack/GitHub/S3/SMTP tokens, anything authenticating to an external system —
is already done. ADR-0086 (building on ADR-0070/0062) made those owner-scoped
`integrations` rows, AES-256-GCM encrypted at rest under per-scope workspace keys. B1
does **not** touch that surface.

What remains is the irreducible **boot-trust core**: the handful of values a freshly
provisioned box must already hold before any service can start — chiefly
`COLLECTIVE_ROOT_KEY` (🔴 catastrophic if lost: it wraps every `workspace_keys` row),
`COLLECTIVE_SIGNING_KEY_PEM` (gateway + notifier fail to start without it, ADR-0071),
the Postgres password inside `DATABASE_URL`, and the Keycloak admin bootstrap. ADR-0075
named the mechanism "decided in B1, kept target-portable"; ADR-0076 fixed the *interface*
(an env-file at `/etc/collective/env`, root-only) but explicitly deferred the *mechanism
that writes it* to B1. This ADR is that mechanism.

Two further facts shaped the decision:

- **ADR-0083** already made the *provider* a detail behind one module contract (AWS +
  Hetzner under the same seam). The secret source wants the same treatment: a detail
  behind one interface, chosen per deployment, not an architectural commitment.
- The catalog (`docs/runbooks/secrets-setup.md`) has carried a standing line — "store it
  in a secret manager" — and a standing gap: a rotation *plan* for `COLLECTIVE_ROOT_KEY`
  with **no tool** to execute it ("never rotate by just swapping the value"). B1 makes the
  first concrete for AWS and closes the second.

## Decision

### Principle: the secret *source* is a detail; the env-file is the universal interface

The application's contract is unchanged and unchangeable here: every service reads plain
environment variables (the ADR-0076 env-file at `/etc/collective/env`). **No service learns
what a secret store is.** Above that line sits a single swappable *secret source*, selected
by one switch:

```
SECRET_SOURCE = file | ssm        (default: file)
```

- **`file`** — today's posture and the Hetzner/local default: the env-file (and the signing
  PEM file) are hand-populated / escrowed on the box. The shim validates their presence and
  does nothing else.
- **`ssm`** — the AWS implementation: the shim fetches the boot-trust values from SSM
  Parameter Store and **materializes the same env-file**, then exits. Compose reads the
  env-file exactly as before.

`SECRET_SOURCE` **is** the portability escape hatch — the direct analogue of ADR-0083's
provider variable. A future provider (Hetzner secret store, Vault, SOPS-age) is a third
case in one `case` statement, not a change anywhere above the shim.

### SSM is the AWS implementation; IAM instance role + KMS is the boot trust root

- Boot-trust values live as **SecureString** SSM parameters under one prefix
  (`/collective/prod/<VAR>`), encrypted by a **dedicated KMS key** (not the AWS-managed
  default key — a customer-managed key whose policy we own).
- The box's **EC2 instance role** (instance profile attached by the module) grants exactly
  `ssm:GetParameters` + `ssm:GetParametersByPath` on that prefix **only**, and
  `kms:Decrypt` on that one key **only**. Nothing wider.
- **There is no bootstrap secret on disk.** The trust root is the IAM instance identity +
  KMS — the box proves who it is via its instance role (IMDSv2, already required in the
  module), and KMS decrypts. No long-lived AWS key, no seed token, nothing to escrow on the
  box to fetch the secrets. This is the property that makes SSM worth choosing over "scp an
  env-file": the boot trust is the machine's own identity, granted least-privilege by Tofu.
- Parameter **values are never committed**: the Tofu variables that seed them are marked
  `sensitive`, have no defaults, and are supplied by the operator via `TF_VAR_*` or a
  gitignored `secrets.auto.tfvars` (the `.gitignore` already excludes `*.tfvars`). A
  committed `secrets.auto.tfvars.example` documents the shape.

### The multi-line signing PEM rides a key-file, not the env-file

A docker `env_file` holds single-line `KEY=value` only; `COLLECTIVE_SIGNING_KEY_PEM` is a
multi-line PEM that services read as a *value* (ADR-0071). The acceptance overlay already
solved this by interpolating the PEM through the host shell's `environment:`. B1 adopts the
same shape for the real prod stack:

- The shim writes the PEM to a **`0600` key-file** (`/etc/collective/collective-signing.pem`),
  separate from the env-file — in `ssm` mode from its SecureString parameter, in `file` mode
  pre-placed by the operator.
- `deploy.sh` exports `COLLECTIVE_SIGNING_KEY_PEM="$(cat <key-file>)"` before `compose up`.
- The base prod `compose.yml` interpolates it into **gateway + notifier** `environment:`
  (mirroring the acceptance overlay). This closes a latent gap: the base prod compose
  carried **no** PEM path, so the stack could not boot. The app still reads a plain env var;
  it is the env-file's single-line limitation, not the app, that is being worked around.

### Rotation semantics (`COLLECTIVE_ROOT_KEY` re-wrap)

`COLLECTIVE_ROOT_KEY` must never be rotated by swapping the value — that orphans every
`workspace_keys` row. Rotation is a **re-wrap**, and B1 ships the tool
(`tools/rewrap-root-key`):

1. **Both roots present during the transition.** SSM holds the new root alongside the old
   (a second parameter / the prior version retained). The tool reads both — old to decrypt,
   new to encrypt.
2. **One transaction, fail-loud-never-partial.** Every `workspace_keys` row is re-wrapped in
   a single DB transaction: unwrap with the old root, re-wrap with the new, write back
   (`rotated_at = now()`). A half-rotated table is unreadable data, so any error rolls the
   whole transaction back — there is no partial-success state.
3. **Verified before commit.** Each re-wrapped value is decrypt-round-tripped under the new
   root before the transaction commits; a row that cannot be unwrapped by the *old* root
   aborts the run (it guards against double-application and a wrong "old" key).
4. **Retire old last.** Only after a clean commit + verification is the old SSM parameter /
   version retired. The re-wrap reuses `libs/skills.WrapKey/UnwrapKey` verbatim — the same
   primitives the services use — so there is zero chance of wire-format drift.

### Cleanups folded in (ADR-0071 / ADR-0075 debt)

- `INTERNAL_SERVICE_TOKEN` — a dead stub since ADR-0071 removed the mechanism — is dropped
  from `.env.example`.
- The **prod** `DATABASE_URL` uses `sslmode=require` (NFR6; ADR-0075). Dev/CI/acceptance
  defaults stay `sslmode=disable` deliberately.
- The deployed (hardened) realm carries **no seeded credentials** — verified: B4's
  `infra/prod/keycloak/realm-template-prod.json` has `"users": []`. The dev realm keeps
  its dev passwords.

## Alternatives considered

- **Hand-populated env-file only (status quo, no rotation, no KMS).** Portable and simple,
  but it makes the box hold the catastrophic root key in cleartext on disk with no managed
  source and no rotation path. Kept as the `file` *default*; not enough on its own for the
  hosted installation.
- **AWS Secrets Manager.** First-class rotation lambdas and versioning, but per-secret cost
  and a heavier API than the boot-trust handful needs. SSM SecureString + a customer KMS key
  gives encryption-at-rest, IAM-scoped access, and versioning at this scale for effectively
  free. Revisit only if managed auto-rotation of provider credentials enters scope.
- **Docker secrets (compose/swarm).** Swarm-mode coupling we don't run; file-mount semantics
  that don't fit the env-var contract; no cross-provider story.
- **SOPS-age (encrypted file in git).** Genuinely portable and a strong contender for the
  *Hetzner* default later, but it still needs an **age private key on the box** to decrypt —
  a bootstrap secret on disk, the exact thing the IAM-role approach removes on AWS. It slots
  in cleanly as a future `SECRET_SOURCE=sops` case if/when Hetzner is the live target.
- **Teaching a service to read SSM directly.** Rejected on sight — it would couple the
  application to a provider, the precise inversion of ADR-0083's principle. The shim keeps
  the coupling at the edge.

## Consequences

- The secret-source question becomes permanently low-stakes, exactly like the provider
  question: a new source is one `case` in `fetch-secrets.sh` plus its own provisioning; the
  env-file interface above it never moves.
- `COLLECTIVE_ROOT_KEY` rotation is, for the first time, an executable, fail-safe procedure
  rather than a runbook warning — the production checklist's "rotation plan… no automated
  tool yet" line is retired.
- AWS gains a least-privilege boot trust root (instance role + customer KMS key, prefix- and
  key-scoped) with no on-disk bootstrap secret. The same drill that proves the box
  (ADR-0083) extends to proving the SSM round-trip.
- The base prod stack is bootable for the first time (the PEM path existed only in the
  acceptance overlay before).
- **Human gate (unchanged from ADR-0083):** the live SSM round-trip and `tofu apply` need real AWS credentials and
  permission to create KMS/SSM/IAM resources; they are manual operator steps.
