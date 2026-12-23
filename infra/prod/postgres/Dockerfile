# Collective postgres image: postgres:16 + pgvector + pgBackRest (ADR-0076 B2 slice 4).
#
# WHY a custom image: archive_command runs INSIDE the postgres server process,
# so the pgbackrest binary must live in the postgres container — a standalone
# sidecar image cannot archive WAL. This one image serves three roles:
#   - the postgres service (WAL archiving via archive_command)
#   - the pgbackrest sidecar (scheduled fulls; backup-scheduler.sh)
#   - the restore path (infra/prod/restore.sh runs pgbackrest restore in it)
# so archive/backup/restore always share one pgbackrest version + config.
#
# pgvector (the `vector` extension, #991) installs from the same PGDG repo as
# postgresql-16-pgvector, so it matches the server's major version. The
# migration runs CREATE EXTENSION; this only ships the files.
#
# pgBackRest installs from the PGDG apt repo the base image already carries
# (current upstream release, not Debian's lagging snapshot). Repo location,
# credentials and the cipher passphrase are NOT baked in: they arrive as
# PGBACKREST_* env from the env-file (infra/prod/env.example §G);
# pgbackrest.conf holds only environment-independent invariants.
FROM postgres:16

# ca-certificates is REQUIRED: pgbackrest verifies the S3 endpoint's TLS cert,
# and the postgres:16 base (debian-slim) ships no CA bundle — without it
# stanza-create/archive-push fail with "[095] unable to get local issuer
# certificate" and the box can never bootstrap backups. --no-install-recommends
# means it is NOT pulled in transitively, so name it explicitly. Installing the
# package runs update-ca-certificates (postinst), populating /etc/ssl/certs.
RUN apt-get update \
 && apt-get install -y --no-install-recommends pgbackrest postgresql-16-pgvector ca-certificates \
 && rm -rf /var/lib/apt/lists/* \
 # Runtime dirs owned by the postgres user: the async archive spool, and the
 # default posix repo path (the local-acceptance repo volume mounts there —
 # prod uses repo1-type=s3 and never touches it).
 && mkdir -p /var/spool/pgbackrest /var/lib/pgbackrest \
 && chown postgres:postgres /var/spool/pgbackrest /var/lib/pgbackrest

COPY infra/prod/postgres/pgbackrest.conf /etc/pgbackrest/pgbackrest.conf
COPY infra/prod/postgres/backup-scheduler.sh /usr/local/bin/backup-scheduler
RUN chmod 0644 /etc/pgbackrest/pgbackrest.conf \
 && chmod 0755 /usr/local/bin/backup-scheduler
