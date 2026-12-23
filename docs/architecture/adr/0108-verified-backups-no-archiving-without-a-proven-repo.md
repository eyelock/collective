# ADR-0108 — Verified backups: a box never archives WAL without a proven repo

**Status:** Accepted
**Date:** 2026-06-15
**Relates:** completes ADR-0076 (pgBackRest PITR), uses ADR-0101 (SSM secret source), composes with ADR-0107 (provisioning self-heal + verify gate), scoped per-box by ADR-0103/0104 (installation model)

---

## Context

ADR-0076 designed pgBackRest PITR to S3. `archive_mode=on` with a backend that is
not wired up (no S3 permission, no repo config, no stanza) is a dangerous state:
pgBackRest falls back to a local repo, `archive-push` fails on every WAL segment,
and Postgres retains every segment until the disk fills.

The mirror image is also a problem. A deploy gate that requires a healthy backup
sidecar (ADR-0107) cannot go green while the backend is unwired, so it blocks the
deploy of its own fix.

The root failure is structural:

> **WAL archiving was enabled, and gated on, independently of whether a backup repo actually worked.** A missing or misprovisioned backend is invisible until the disk fills and the database dies — or until it wedges the deploy.

This must be **impossible by construction** for every installation. Backups are **per-box** (collectives c0/c1/… share one Postgres), so the requirement is that *every installation gets a verified backend, or it doesn't archive — and either way the deploy completes.*

---

## Decision

### 1. The invariant

**A box never runs with `archive_mode=on` unless the repo is proven reachable.** Archiving and a proven backend are inseparable. This alone rules out the failure: no working repo ⇒ no archiving ⇒ no WAL hoard ⇒ no disk-fill. And a repo that isn't proven **degrades** the box (no PITR, paged) rather than blocking it.

### 2. The backend — provisioned in Terraform, configurable for shared **and** dedicated buckets

Both modes are supported from the start, via variables (no hard-coding):

- `backup_bucket` — defaults to the existing state bucket `collective-archive-<account>`; set a name to use/create a **dedicated** bucket instead.
- `backup_prefix` — default `pgbackrest`.

- **Auth: the instance role, always path-scoped.** The `collective-box` role gets an S3 policy scoped to `arn:aws:s3:::<backup_bucket>/<backup_prefix>*` (+ `s3:ListBucket` gated by a prefix condition) and nothing else. pgBackRest uses `repo1-s3-key-type=auto` — **no static keys, nothing to rotate**, same identity the box already uses for SSM/KMS. In *shared* mode this is what keeps the box able to write backups but unable to read or touch the `tofu/` state in the same bucket.
- **Config reaches the box the same way every other config does (ADR-0101) — never via cloud-init.** The non-secret repo config (`PGBACKREST_REPO1_TYPE/_S3_BUCKET/_S3_REGION/_PATH/_S3_KEY_TYPE`, the alert topic ARN) and the one secret (the cipher passphrase) are published to SSM by Terraform. A `SECRET_SOURCE=ssm` box picks them up automatically (`fetch-secrets.sh` reads the whole prefix); a `SECRET_SOURCE=file` box gets them in its operator-placed `/etc/collective/env` (catalogued in `env.example §G`). Because nothing here flows through `user_data`, a backup-config change **never touches cloud-init and so never threatens to replace the instance** — the concern that would otherwise argue for `user_data_replace_on_change = false` does not arise for this change, and ADR-0107's value stands unchanged.
- **Encryption: client-side cipher (`aes-256-cbc`, passphrase in SSM) + bucket SSE** — defense in depth; a bucket compromise still doesn't expose backup contents.
- **Retention: daily full, `repo1-retention-full=7`** (~1 week of PITR for a small DB).

### 3. The guardrail + visibility — fail-degraded, paged

- **Deploy-time backup gate.** Before bringing Postgres up, `deploy.sh` probes the S3 repo with the instance role.
  - Reachable → start with `archive_mode=on` (normal).
  - **Unreachable → start with `archive_mode=off` and page.** The app stays up and serving; WAL recycles freely; a disk-fill from hoarding is impossible. Repair the repo, redeploy, archiving re-enables.
  - *Not* fail-closed: a backup hiccup must never block the deploy of its own fix, nor take the app down.
- **The sidecar and the verify gate are degraded-aware.** When `archive_mode=off`, `backup-scheduler.sh` does not thrash trying to create a stanza against a repo that isn't proven — it logs the degraded state and idles (unhealthy-but-not-restart-looping). ADR-0107's `provision-verify.sh` "Backups" check reports **degraded (paged)** instead of failing the end-to-end gate, so the deploy still completes green. pgBackRest is removed from the *fatal* health gate and reported non-fatally after the app is up.
- **Alarms (belt-and-suspenders, Terraform-managed SNS):**
  - root disk usage ≥ 80% (the direct backstop against a silent WAL hoard between deploys),
  - the deploy-time gate's "archiving disabled" page,
  - pgBackRest sidecar unhealthy after the app is up.

---

## Consequences

- A WAL-driven disk fill is ruled out: archiving cannot be on without a proven repo, and the disk can't silently fill.
- A deploy hang on an unproven backend is ruled out: such a backend degrades-and-pages instead of wedging the health gate.
- Every future installation gets backups **by construction** (Terraform) plus a guardrail that **fails safe and pages** rather than failing silent and crashing.
- **Deliberate trade-off:** if the backend breaks, the box runs *without PITR backups* until fixed — but it stays **up** and **pages** you. For a small DB, availability + a loud alert beats backup-continuity + a silent disk-fill.
- A **dedicated** backups bucket (full isolation from Terraform state) is one variable away when an installation wants it.
- The **cipher passphrase is now a critical secret** — lose it and existing backups are unreadable. Stored in SSM under the `collective-secrets` KMS key like the others; called out in the runbook.

---

## Implementation

All Terraform changes are **additive** (Tofu safety protocol: `state list` cross-referenced against config, ADD never rewrite, `plan` reviewed before `apply`). The `plan` is `+N` creates with **zero** destroy/replace — in particular the instance is **never** replaced, and `user_data_replace_on_change` stays `true` (ADR-0107) because no `user_data` changes here.

- **Terraform** (`infra/terraform/providers/aws/`):
  - `backups.tf` — path-scoped S3 IAM policy on the `collective-box` role (`<bucket>/<prefix>*` only); the cipher-pass SSM **SecureString**; the non-secret `PGBACKREST_*` repo config as SSM **String** params (so `SECRET_SOURCE=ssm` boxes are complete); the `backup_bucket`/`backup_prefix` locals (shared-or-dedicated).
  - `alerts.tf` — the ops SNS topic + optional email subscription + its ARN in SSM + `sns:Publish` for the box role. The single page target.
  - `variables.tf` / `secrets.auto.tfvars.example` — `backup_bucket`, `backup_prefix`, `pgbackrest_cipher_pass`, `alert_email`.
  - *No* `main.tf` / `cloud-init.yaml.tftpl` change: config reaches the box via the secret source (ADR-0101), not the bootstrap.
- **Scripts** (`infra/prod/`):
  - `env.example` §G — `PGBACKREST_REPO1_S3_KEY_TYPE=auto` (instance role); static `S3_KEY`/`S3_KEY_SECRET` dropped to comments for non-AWS S3-compatibles only.
  - `compose.yml` — `archive_mode=${COLLECTIVE_ARCHIVE_MODE:-off}` (defaults off).
  - `deploy.sh` — the **backup gate** (probes the S3 repo with the instance role, sets `COLLECTIVE_ARCHIVE_MODE=on` only when reachable, else off + page), layered onto ADR-0107's self-heal + verify; pgBackRest removed from the *fatal* health gate and reported non-fatally afterward.
  - `provision-verify.sh` — the "Backups" check made degraded-aware: `archive_mode=off` reports degraded (paged), not a gate failure.
  - `postgres/backup-scheduler.sh` — idles in the degraded state instead of restart-looping a stanza-create against an unproven repo.
  - `autoupdate.sh` — disk watch on every 5-min tick: pages the SNS topic at ≥80%, debounced, re-arming on recovery.
  - `restore-drill.sh` — the **B6 gate**: `check` + a full exists + scratch restore + `pg_controldata` validation; pages on failure.
- **Docs** (`docs/runbooks/`): `backups.md` (config + confirm + restore drill) and `incident-disk-full.md` (the WAL/disk recovery playbook).
