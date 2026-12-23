# Cutting over to the three-layer box (ADR-0163)

Move an installation from the single-stack box to the three-layer split (infra layer + prod/edge channels), **keeping c1's data**, with the old box as instant rollback. This is the ADR-0163 **(B) fresh-box-restore, parallel-then-flip** cutover: stand a new box up alongside the live one, restore c1 into it, validate, then flip — never an in-place mutation of the running box.

**Do the [rehearsal](#0-rehearse-first-mandatory) first.** It proves the restore + transform + two-channel bring-up on real infrastructure, prod-safe, before you touch anything that serves a tenant.

## What you end with
- **New box:** infra layer + prod channel (`c1`+ on the current stable tag) + edge channel (`c0` on the release candidate), tenant data restored, both channels reachable by host.
- **Old box:** untouched and running — instant rollback until you decommission it.

## Prerequisites
- The **rehearsal is green** (below) — the same machinery, proven on a throwaway box.
- A **verified recent c1 backup** in the pgBackRest repo (ADR-0108 posture; the restore reads it read-only).
- `<edge-tag>`, a release candidate, **tagged and built** (edge channel's image) — see [channel-promotion.md](./channel-promotion.md).
- AWS creds; the deploy SSH key; your **c1 username + password** for the login proof.
- DNS: this runbook assumes `c1`/`c0`/apex/`*` resolve via **plain A-records** (no EIP) in zone `<zone-id>`, TTL 60, pointing at the serving box (pinned via `dns_target_ip` in `prod.local.tfvars`; keep that pin equal to the records).

---

## 0. Rehearse first (mandatory)
Prove the whole chain on a **throwaway** box — nothing here touches a tenant (read-only backup, box always destroyed):

```bash
LOGIN_USER_PROD=<your c1 username> LOGIN_REALM_PROD=c1 \
CADDY_REAL_DNS=1 DRILL_DOMAIN=drill.collectives.eyelock.net \
EDGE_TAG=<edge-tag> \
  ./infra/prod/two-channel-drill.sh <prod-tag>
```
Name both tags: `<prod-tag>` is the current stable tag and `<edge-tag>` the release candidate. Without
them the script takes the prod tag from the stored `DESIRED_VERSION` and an old release candidate
(`v0.6.0-rc.1`) for edge.

Point `c1.drill.collectives.eyelock.net` / `c0.drill...` at the drill box for ACME. A **GREEN receipt** — c1 restored, keycloak DB extracted + login-proven, both channels healthy on their tags — is the gate. Only proceed to the cutover once it's green.

---

## The cutover

### 1. Stand up the new box (alongside the old)
Isolate it in its own tofu workspace so the **live box's state is never touched**. Three flags matter:

- `enable_dns=false` — if the default workspace already owns the zone + records, a second `enable_dns=true` apply creates a duplicate zone AND rewrites the parent NS delegation at it (breaks live DNS).
- `enable_ssm=false` — the box starts in file-mode (drill-style hand-placed secrets, no autoupdate). The `enable_ssm` bootstrap is deferred to decommission: singleton resources aside (now workspace-scoped), flipping it later **replaces the box** (`user_data` change), so it must land when the box is rebuilt properly, not while it serves traffic.
- `enable_archive_read=true` — the restore needs the read-only repo role.

```bash
cd infra/terraform/providers/aws
tofu init -reconfigure -backend-config=prod.backend.hcl -input=false
tofu workspace new cutover
tofu plan  -var-file=prod.tfvars -var-file=prod.local.tfvars -var enable_dns=false -var enable_ssm=false -var enable_archive_read=true
# REVIEW — expect all-creates, zero destroys, NO route53/KMS/SSM resources
tofu apply -var-file=prod.tfvars -var-file=prod.local.tfvars -var enable_dns=false -var enable_ssm=false -var enable_archive_read=true
```

### 2. Restore + transform + bring up both channels on it
Run the same drill against the box you just stood up, in **keep** mode (it does NOT tear this box down):

```bash
DEPLOY_HOST=$(tofu output -raw public_ip) \
LOGIN_USER_PROD=<your c1 username> LOGIN_REALM_PROD=c1 \
CADDY_REAL_DNS=1 DRILL_DOMAIN=drill.collectives.eyelock.net \
EDGE_TAG=<edge-tag> \
  ./infra/prod/two-channel-drill.sh <prod-tag> --keep
```
This restores c1 into `collective_prod`, extracts Keycloak into its own DB, seeds c0 into `collective_edge`, brings up the prod channel (`<prod-tag>`) + edge channel (`<edge-tag>`), and proves both logins. `--keep` leaves the box up and validated.

> The drill was built for a throwaway box; here it runs against a prod-grade one. The restore only *reads* the archive; the box's own (prod) IAM has archive-write for backups going forward. Watch the receipt.

### 3. Validate, then promote off the drill config
Confirm on the drill hostname (real Caddy/ACME) that `c1.drill…` serves the restored c1 and `c0.drill…` serves the RC. Spot-check c1 data (your login, a known project/agent).

Then swap the box from drill config to real-domain config — the drill wrote a drill-only Caddyfile and `INSTALLATION_DOMAIN=$DRILL_DOMAIN` into the channel env-files, which breaks the browser OAuth flow on the real hostnames (token-endpoint curls still pass, so this is invisible until a real UI login):

```bash
./infra/prod/promote-cutover-domain.sh <NEW_BOX_IP> collectives.eyelock.net <prod-tag> <edge-tag>
```

### 4. Flip (the moment of cutover)
With plain A-records at TTL 60, flip and rollback propagate in ~1 minute. Update **all four records**, including the wildcard:

```bash
aws route53 change-resource-record-sets --hosted-zone-id <zone-id> --change-batch '{
  "Comment":"ADR-0163 cutover: repoint to the three-layer box",
  "Changes":[
    {"Action":"UPSERT","ResourceRecordSet":{"Name":"c1.collectives.eyelock.net.","Type":"A","TTL":60,"ResourceRecords":[{"Value":"<NEW_BOX_IP>"}]}},
    {"Action":"UPSERT","ResourceRecordSet":{"Name":"c0.collectives.eyelock.net.","Type":"A","TTL":60,"ResourceRecords":[{"Value":"<NEW_BOX_IP>"}]}},
    {"Action":"UPSERT","ResourceRecordSet":{"Name":"collectives.eyelock.net.","Type":"A","TTL":60,"ResourceRecords":[{"Value":"<NEW_BOX_IP>"}]}},
    {"Action":"UPSERT","ResourceRecordSet":{"Name":"*.collectives.eyelock.net.","Type":"A","TTL":60,"ResourceRecords":[{"Value":"<NEW_BOX_IP>"}]}}
  ]}'
```

Immediately pin the same IP in Terraform so config = reality and a stray apply can never revert the flip: set `dns_target_ip = "<NEW_BOX_IP>"` in the git-ignored `prod.local.tfvars` (not committed), and prove the pin with a plan in the **default** workspace — the four `aws_route53_record` resources must show **no changes**. (The records derive from `dns_target_ip` when set; empty falls back to the workspace's own box IP.)

### 5. Hand over the backups (do NOT skip)
The moment DNS moves, the old box's database is stale and the new box's is the real one — but the new box restored with a **read-only** repo role and is NOT archiving. Until this step, live data has no PITR:

```bash
# a. Quiesce the old box — stop its stack so the stale cluster stops writing
#    backups/WAL to the repo (rollback = start it again + repoint DNS):
ssh deploy@<OLD_BOX_IP> 'cd /opt/collective && sudo docker compose -f compose.yml --env-file /etc/collective/env down'

# b. Grant the new box archive-WRITE (in-place IAM change, box untouched):
tofu workspace select cutover
tofu apply -var-file=prod.tfvars -var-file=prod.local.tfvars -var enable_dns=false -var enable_ssm=false \
  -var enable_archive_read=true -var enable_archive_write=true   # plan first; expect 1 add (IAM policy)

# c. On the new box: prove archiving, then take an immediate full —
#    queued WAL flushes on its own once IAM allows:
#    pgbackrest --stanza=collective check && pgbackrest --stanza=collective --type=full backup
```

### 6. Watch, then commit or roll back
- **Good:** c1 healthy on the new box, `pgbackrest info` shows a full backup from the NEW timeline. Leave the old box instance running (stack stopped) as rollback for hours/days.
- **Disaster:** repoint the A-records back to the old box with the same UPSERT (+ revert the tfvars pin), start its stack again. c1 is back on the known-good box; diagnose the new one offline.

### 7. Decommission (later, once confident)
A deliberate follow-up, not part of the cutover itself:
- Tear down the old box and reconcile state so `cutover` becomes the canonical prod (migrate the box's state, or retire the default workspace's box resources).
- Remove the `dns_target_ip` pin once the canonical workspace's own box IS the live one.
- The `enable_ssm` promotion (SSM bootstrap, autoupdate timer, alerts publish, data on the persistent EBS volume) lands HERE — it replaces the box (`user_data` change), so it needs a maintenance window and a data carry-over (brief write-freeze + dump/restore, or PITR from the now-working archive). Before that step, a box in file mode: deploys are manual `deploy.sh --channel`, and the box's data lives on its root disk — the archive from step 5 is what protects it.

---

## Safety summary
- Old box is **untouched** until the DNS repoint, and stays up as rollback after.
- The restore reads the pgBackRest repo **read-only**; c1's live data is never written by the cutover.
- The new box is a **separate tofu workspace** — the live box's state is never in a plan that could destroy it.
- Every `tofu` step is **plan-first, reviewed, then apply** (the Tofu safety protocol, `collective-infra`).
