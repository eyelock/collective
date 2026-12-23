# Rollout runbook — ADR-0112 multi-tenant provisioning + persistent data volume

The order of operations for moving a box to declarative multi-tenant provisioning with a
persistent data volume ([ADR-0112](/architecture/adr/0112-declarative-tenant-provisioning-and-persistent-data.md)).

> **This is a destructive cutover.** It replaces the box and destroys its root volume. Do it
> only on a box with no data you need. Later rebuilds keep the persistent volume.

## Before you start

- A release that carries ADR-0112 is tagged and its images are built (all release jobs green).
- A verified backup exists, or the box holds nothing you need.
- Operator AWS credentials. Secret values are written by an operator and never shared or
  committed.

## 1. Prepare SSM

1. Write the collectives manifest to `/collective/prod/COLLECTIVES_MANIFEST` (JSON):
   `{"collectives":[{"slug":"c0","name":"…","hostname":"…","seed":true},{"slug":"c1","name":"…","hostname":"…","owner":{"username":"…","email":"…","display_name":"…"}}]}`.
   Malformed JSON fails the converge step, with nothing partially applied.
2. Make sure the demo passwords exist (`infra/prod/gen-secrets.sh` writes them). The seed
   logs in as the demo users, so it fails without them.
3. Set `/collective/prod/DESIRED_VERSION` to the release **before** the box boots.

## 2. Plan and apply

```bash
cd infra/terraform/providers/aws
tofu init -reconfigure -backend-config=prod.backend.hcl
tofu plan -var-file=prod.tfvars -var-file=prod.local.tfvars
```

The plan must show the instance replaced, the data volume and its attachment created, and DNS
records updated. It must not destroy the KMS key, IAM roles, SSM parameters or either bucket.
If anything else is in the plan, stop. Then run `tofu apply` with the same var files. An
attach race (`VolumeInUse`) clears on a second apply.

## 3. Verify

| Check | What it shows |
|---|---|
| `cloud-init status`; volume mounted at `/mnt/collective-data` | device discovery and mount |
| `/opt/collective/VERSION` names the release; containers healthy | autoupdate and deploy |
| `SELECT slug,hostname FROM collectives` lists each collective | converge against Keycloak and Postgres |
| seed log completes | demo data seeded |
| `provision-verify.sh` green | issuers, platform agents and host routing |
| a login to each collective in a clean browser | the end-to-end path |

Bring-up retries every five minutes, so look for a step that is stuck, not one that failed once.

## Backups

This rollout does not prove backups. Until the repository is configured and a restore drill
has passed ([restore-drill.md](../data/restore-drill.md)), treat the box as having none.

## Rollback

Before the apply nothing has changed. After it, fix forward and re-apply; the data volume
persists across re-applies.
