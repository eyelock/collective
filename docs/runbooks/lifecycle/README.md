<!-- audience: operator -->
# Lifecycle — standing the installation up

Build-once procedures: greenfield to a running installation with collectives and
Partners on it. Roughly in the order you'd run them.

- [provision.md](provision.md) — `infra/terraform`: zero to an ssh-able Docker host
  (the AWS provider implementation; Hetzner is the stubbed second).
- [cloud-bootstrap.md](cloud-bootstrap.md) — c0 bring-up on the box: the installation itself, once.
- [secrets-setup.md](secrets-setup.md) — every secret each service needs, what must
  match across services, the production checklist.
- [realm-hardening.md](realm-hardening.md) — production realm import posture and the verify checklist.
- [c1-bootstrap.md](c1-bootstrap.md) — provisioning a collective into a running installation.
- [multi-tenant-rollout.md](multi-tenant-rollout.md) — ADR-0112 multi-tenant provisioning + persistent box.
- [provision-partner.md](provision-partner.md) — `tools/provision-partner`: the
  `invite` path, the dev/ops `direct` path, and `platform-admin` (the first platform
  model admin; also the upgrade note for existing grants).

See also: [Change management](../change/README.md) once it's running ·
[Incident response](../incident/README.md) when something breaks.
