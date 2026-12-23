<!-- audience: operator -->
# Runbooks

Operator procedures, grouped by the moment you're in. Pick the family that matches
what you're doing right now.

## 🔴 Something's wrong → [Incident response](incident/README.md)

The box is misbehaving and you need to find out why. Triage is indexed by
**symptom**, not by service — start at the [service-down hub](incident/service-down.md)
when you're not yet sure which service is at fault.

## 🏗 Standing it up → [Lifecycle](lifecycle/README.md)

Greenfield to running: provision a box, bring up a collective, lay down secrets,
harden realms, add tenants and Partners. Build-once procedures.

## 🔑 Who can do what → [Operator roles & access](operator-roles.md)

The access model behind every other runbook here: which capability
(bootstrap / release / support·operate / support·observe / observe·audit /
break-glass) a task needs, the `release/` vs `custody/` secret split, and why
the two read-only roles stay distinct (ADR-0125).

## 🚀 Shipping a change → [Change management](change/README.md)

Move a running box safely: deploy and rollback, the Keycloak→Postgres migration,
the composite-FK preflight, and containerized acceptance.

## 💾 Protecting data → [Data & recovery](data/README.md)

Backups and the restore drill — how recovery is configured, confirmed, and proven.

## 🧪 Local dev → [Dev](dev/README.md)

Contributor procedures (not operator): the local `make dev` happy path and the
email dev harness.

---

> **New to incident response here?** The whole diagnostic core is
> provider-agnostic — the same `docker` / `docker compose` / `psql` steps work on
> the AWS box and the Hetzner box. Only "grow the disk" and "fetch a secret"
> differ, and those are isolated in a per-provider appendix.
