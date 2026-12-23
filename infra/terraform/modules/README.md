# The Collective box — module contract

> Implements [ADR-0076](../../../docs/architecture/adr/0076-iac-cd-pipeline-and-portability.md)
> ("provider is a detail") and [ADR-0083](../../../docs/architecture/adr/0083-two-providers-jurisdiction-chooses.md)
> (two providers, jurisdiction chooses).

ADR-0076 confines the provider-specific surface to **one thin module with a documented
contract**. This file *is* the contract. Each `providers/<name>/` directory is one
**implementation** of it. The deploy chain above the box (images, `compose.yml`, Caddy,
`deploy.sh`, backups) is provider-blind and depends only on what this contract promises.

A provider implementation is **valid** when it passes the portability drill
(`infra/terraform/drill.sh`): apply → cloud-init → SSH as the deploy user → `docker compose
version` → destroy → zero residue. The drill is the cross-provider conformance test (ADR-0083).

`providers/aws/` is the first implementation.
`providers/hetzner/` is the second (not yet implemented; it remains the EU-sovereign
default per ADR-0075 — AWS EU regions stay US-parented under the CLOUD Act).

---

## What the contract provides

The four provider-shaped things, and nothing else:

1. **A Linux VM with Docker** — Ubuntu LTS, `t3a.medium`-class by default, booted via the
   **shared cloud-init** (`modules/cloud-init.yaml.tftpl`, written once here, consumed by
   every provider): docker engine + compose plugin, a non-root deploy user with the operator's
   SSH key, SSH hardening (key-only, no root, no passwords), unattended security upgrades, log
   rotation, and the fixed dirs the deploy script writes (`/opt/collective`, `/etc/collective`).
2. **A firewall** — inbound 22 restricted to `allowed_ssh_cidrs`, 80 + 443 open to the world.
3. **A DNS zone** — *optional, behind `enable_dns`*. The module
   **must apply cleanly with DNS disabled**; outputs are null when off.
4. **An S3-compatible bucket** — versioned, encrypted, public-access-blocked. Holds the
   pgBackRest archive (B6) and any deploy artifacts. Also where the **OpenTofu state** lives
   (see `bootstrap/`).

No provider-managed services in the application path (ADR-0076). Postgres, Keycloak, everything
else runs in the compose stack on the box.

---

## Inputs (every implementation accepts these names)

| Variable | Type | Default | Meaning |
|---|---|---|---|
| `name` | string | `collective` | Name prefix for every resource + tag/label `Project`. |
| `region` | string | — (required) | Provider region/location (AWS `us-east-1`, Hetzner `nbg1`, …). One variable, provider-interpreted. |
| `instance_size` | string | provider default (`t3a.medium`) | VM size class. Default is the `t3a.medium`-class the contract names. |
| `ssh_public_key` | string | — (required) | The operator/deploy SSH **public** key. Authorized for the deploy user; the private half is never in this module or state. |
| `allowed_ssh_cidrs` | list(string) | `["0.0.0.0/0"]` | CIDRs permitted to reach port 22. **Narrow this** — the default is open and only sane behind a bastion/VPN. |
| `deploy_user` | string | `deploy` | The non-root operator account cloud-init creates. Must match `DEPLOY_USER` in the deploy pipeline. |
| `root_volume_gb` | number | `40` | Root disk size (GB). gp3-class. |
| `enable_dns` | bool | `false` | Turn on provider DNS wiring. Off by default. |
| `domain` | string | `""` | Apex/zone name when `enable_dns = true` (e.g. `collective.example.com`). |
| `tags` | map(string) | `{}` | Extra tags/labels merged onto every taggable resource. |

## Outputs (every implementation returns these names)

| Output | Meaning |
|---|---|
| `public_ip` | The box's public IPv4. `DEPLOY_HOST` for the release pipeline. |
| `ssh_command` | Ready-to-paste `ssh <deploy_user>@<ip>` for the drill / first login. |
| `bucket_name` | The S3-compatible bucket name (pgBackRest archive + artifacts + state). |
| `bucket_endpoint` | The S3-compatible endpoint URL (AWS regional S3 / Hetzner object-storage). |
| `bucket_region` | Region the bucket lives in (pgBackRest / state backend config). |
| `zone_id` | DNS zone id when `enable_dns`, else `null`. |
| `zone_nameservers` | Delegation nameservers when `enable_dns`, else `null`. |

An implementation that returns these outputs and passes the drill is a drop-in home for a
collective (ADR-0083: deployment-per-collective, provider-per-jurisdiction).

---

## How an implementation is structured

```
modules/
  README.md              ← this contract
  cloud-init.yaml.tftpl  ← the shared, provider-agnostic box bootstrap
providers/
  aws/                   ← implementation #1 (EC2 + SG + S3 + optional Route53)
    main.tf  variables.tf  outputs.tf  versions.tf  backend.tf  terraform.tfvars.example
  hetzner/               ← implementation #2 (not yet implemented; ADR-0083)
bootstrap/               ← one-time state-bucket creation (chicken-and-egg)
drill.sh                 ← the portability / conformance drill
```

Each provider dir is a root module you `tofu init/plan/apply` directly. The variable + output
names above are the seam; the resources behind them are the provider's business.

---

## Why a contract and not a shared root module

ADR-0076 deliberately keeps this ~100 lines per provider rather than one mega-module with
`count`-gated provider blocks. Reasons: provider auth/resources differ enough that a unified
module becomes a tangle of conditionals; the drill proves conformance behaviourally, so the
contract can be a *document + matching var/output names* rather than enforced Go-style
interfaces; and a new jurisdiction's provider is a self-contained ~100-line add, reviewable in
isolation, not a diff against everyone else's path.
