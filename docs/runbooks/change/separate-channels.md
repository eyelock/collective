<!-- audience: operator -->
# Separate channels — own roles, keys and network for each

**Goal:** on a three-layer box, each database has its own non-superuser role, the edge channel has its own root key and signing key, and each channel has its own network.

All of it is opt-in. A release that carries these files changes none of it until the parameters below exist. What every release does change: each service in `compose.channel.yml` is given only the settings it lists, not the whole env-file.

## Parameters

All under `/collective/prod/`, as `SecureString`. `fetch-secrets.sh` reads them (split layout).

| Parameter | Effect |
|---|---|
| `PROD_DB_PASSWORD`, `PROD_DB_OWNER_PASSWORD`, `EDGE_DB_PASSWORD`, `EDGE_DB_OWNER_PASSWORD`, `KEYCLOAK_DB_PASSWORD` | Passwords `postgres/setup-roles.sh` gives the roles. On their own they change no login. |
| `DB_ROLES` = `split` | Services, migrate and Keycloak log in as those roles. |
| `CHANNEL_NETWORKS` = `split` | Each channel uses its own network. |
| `EDGE_COLLECTIVE_ROOT_KEY` | The edge channel's root key. |
| `EDGE_COLLECTIVE_SIGNING_KEY_PEM` | The edge channel's signing key. |

Generate passwords and root keys with `openssl rand -hex 32`, and the signing key as the installation's first one was made (`gen-secrets.sh`).

Do the three parts in any order, one at a time, and check both channels after each. Take a backup first.

Every step that runs on the box starts from the same environment:

```bash
cd /opt/collective
set -a; . /etc/collective/bootstrap.conf; set +a
```

### Stop the update timer

Stop it before you store or delete any parameter below, or stop a service. It runs every five minutes, and when a new release is waiting it deploys the channels, which reads the parameters again and restarts the services. In the middle of these steps that can, for example, put a channel on its own network before Postgres and Keycloak have joined it, or start the edge services with the old root key after the data is rewrapped.

```bash
systemctl stop collective-update.timer
# Wait for a run that had already started.
while [ "$(systemctl is-active collective-update.service)" = activating ]; do sleep 10; done
```

Start it again once the part you are doing, or undoing, is finished and both channels are healthy. While it is stopped, no release, tenant manifest change or `C0_SUSPENDED` change is applied.

```bash
systemctl start collective-update.timer
```

To redeploy a channel at the version it already runs:

```bash
./deploy.sh --channel edge "$(cat edge.VERSION)"
./deploy.sh --channel prod "$(cat prod.VERSION)"
```

## Database roles

Stop the [update timer](#stop-the-update-timer) first, for this part and for going back.

1. Store the five passwords.
2. Write them to the box and create the roles. No login changes yet.

   ```bash
   ./fetch-secrets.sh
   ./postgres/setup-roles.sh
   ```

3. Store `DB_ROLES` = `split`, then run step 2 again. The second run of `setup-roles.sh` hands over anything a migration created in between.
4. Converge the infra layer (Keycloak restarts, so logins pause for a few minutes), then redeploy both channels.

   ```bash
   ./deploy-infra.sh
   ```

To go back: delete `DB_ROLES`, run `./fetch-secrets.sh`, `./deploy-infra.sh`, and redeploy both channels. The roles can stay: the admin role can still read and write everything they own. Run `setup-roles.sh` again before turning it back on.

A migration that needs a new extension needs an admin to create it: add it to `setup-roles.sh` beside `pgcrypto` and `vector`.

## Networks

Stop the [update timer](#stop-the-update-timer) first, for this part and for going back.

1. Store `CHANNEL_NETWORKS` = `split`.
2. Write it to the box and converge the infra layer **before** any channel deploy. This restarts Postgres, Keycloak and Caddy.

   ```bash
   ./fetch-secrets.sh
   ./deploy-infra.sh
   ```

3. Redeploy both channels.

To go back: delete the parameter, run `./fetch-secrets.sh`, redeploy both channels, then run `./deploy-infra.sh`.

An infra `docker compose` command run by hand on such a box must also pass `-f compose.infra.channel-networks.yml`. Without it the infra services leave the channel networks until the next `deploy-infra.sh`.

## Edge keys

The edge channel stores data encrypted under its root key, so changing that key means rewrapping what is stored. Never only swap the value. See [rotating the root key](../lifecycle/secrets-setup.md#rotating-collective_root_key-the-re-wrap) for what the tool does; on a three-layer box, for edge alone:

1. Stop the [update timer](#stop-the-update-timer), then the two services that write wrapped keys:

   ```bash
   docker compose -p collective-edge stop gateway registry
   ```

2. Rehearse, then commit. `edge.env` carries the current key and the edge database.

   ```bash
   read -rs COLLECTIVE_ROOT_KEY_NEW; export COLLECTIVE_ROOT_KEY_NEW   # paste the new 64 hex characters
   IMG="ghcr.io/eyelock/collective-rewrap-root-key:$(cat edge.VERSION)"
   run() { docker run --rm --network collective-shared --env-file /etc/collective/edge.env -e COLLECTIVE_ROOT_KEY_NEW "$IMG" "$@"; }
   run --dry-run
   run --yes
   ```

3. Store the same value as `EDGE_COLLECTIVE_ROOT_KEY`, and the new signing key as `EDGE_COLLECTIVE_SIGNING_KEY_PEM`.
4. Run `./fetch-secrets.sh`, redeploy the edge channel, then start the update timer again.

A new signing key ends existing edge sessions and tokens. `prod` keeps the unprefixed keys.
