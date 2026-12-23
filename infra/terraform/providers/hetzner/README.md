# Hetzner — second implementation of the box contract (NOT YET IMPLEMENTED)

> Stubbed per [ADR-0083](../../../../docs/architecture/adr/0083-two-providers-jurisdiction-chooses.md).
> Not yet implemented. Hetzner remains the **EU-sovereign default**
> (ADR-0075): AWS EU regions are US-parented under the CLOUD Act, so an EU
> collective's stack belongs here, not in AWS-EU.

This directory will implement the same contract (`../../modules/README.md`) — the
**same variable + output names**, the **same shared cloud-init**
(`../../modules/cloud-init.yaml.tftpl`) — backed by Hetzner resources:

| Contract piece | Hetzner resource |
|---|---|
| Linux VM + Docker | `hcloud_server` (CCX13 → CCX23), `user_data = templatefile(... cloud-init ...)` |
| Firewall (22/80/443) | `hcloud_firewall` (SSH restricted to `allowed_ssh_cidrs`) |
| SSH key | `hcloud_ssh_key` |
| S3-compatible bucket | Hetzner Object Storage (S3-compatible) — `bucket_endpoint` is the `*.your-objectstorage.com` host |
| DNS (optional) | `hetznerdns_zone` + records behind `enable_dns` |
| State backend | the same Object Storage bucket via the S3 backend (`endpoints`/`skip_*` flags for the non-AWS S3) |

The proof it's a valid home for a collective is the **same drill** (`../../drill.sh`)
passing against it — that is the cross-provider conformance test (ADR-0083).

## Prerequisite (the one human step)

- A Hetzner Cloud project + API token (`HCLOUD_TOKEN`).
- A Hetzner DNS API token if `enable_dns` is used (`HETZNER_DNS_API_TOKEN`).

Until it is implemented, this stub is intentionally empty of `.tf` so `tofu` in the
other roots is unaffected.
