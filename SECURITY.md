# Security Policy

## Reporting a vulnerability

Please do not open a public issue for a security problem. Report it privately through GitHub's
private vulnerability reporting: open the repository's **Security** tab, choose **Report a
vulnerability**, and describe what you found and how to reproduce it. You can also email
support@eyelock.net.

You can expect an acknowledgement within a few days. Fixes are released from `develop` through the
usual release process (see [CONTRIBUTING.md](CONTRIBUTING.md)), and the report is credited unless
you prefer otherwise.

## Supported versions

Only the latest release of Collective receives security fixes.

## Scope

Collective holds members' identities, their agents' access policies, integration credentials and
the interaction ledger. Reports about any of these are in scope, in particular:

- access that bypasses an agent ACL or RBAC check, or reads across collectives (tenancy)
- token validation: Keycloak-issued member tokens and collective-signed JWTs
- exposure of stored integration credentials or the root key
- the release and deploy pipeline (`.github/workflows/`, `infra/`)
