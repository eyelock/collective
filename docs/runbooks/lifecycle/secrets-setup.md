# Secrets & per-service configuration

This runbook is for bringing the platform up **one service at a time** — a production-style
deployment, a staging box, or any environment that is *not* the local `mprocs` happy path. For the
local all-in-one flow (`make dev`), see [dev-setup.md](/runbooks/dev/dev-setup.md); `mprocs.yaml` inlines
the dev-only values so you don't configure anything by hand.

**Read this first:** the variables below are a **shared pool**, not a per-service list. Most are used
by several services (one `DATABASE_URL`, one `OIDC_ISSUER_URL`, one `COLLECTIVE_ROOT_KEY`, …). The
[catalog](#1-configuration-catalog) is the single source of truth for every variable, its dev
default, and its format. The [per-service sections](#3-what-each-service-reads) then just say *which
subset* each service reads and *what for* — they don't redefine anything.

## At a glance

| Scenario | What you set |
|---|---|
| **Local dev (`make dev`)** | Nothing. Every variable has a dev default — either baked into the service or inlined in `mprocs.yaml` (the "Dev default" column shows which). |
| **One service at a time / staging / prod** | Every row flagged **Secret ✓** in the catalog below — generate it and store it in a secret manager — plus point every URL at the real host. Non-secret rows can keep their defaults. |

The **Secret** column marks every variable that carries a credential, wherever it sits in the
catalog — cryptographic keys, the DB password inside `DATABASE_URL`, the Anthropic key, the Slack
token. Those are the only values you must generate and protect; everything else is URLs, ports,
identifiers, and toggles.

---

## 1. Configuration catalog

Every variable the platform reads, whether it carries a credential, its dev default, and which
services use it. "Dev default" is what applies under `make dev` — a value baked into the service,
unless noted as coming from `mprocs.yaml`.

### A. Cryptographic & trust material

| Variable | Secret | Dev default | Used by | What it is |
|---|---|---|---|---|
| `COLLECTIVE_ROOT_KEY` | **✓** | `0000…0000` *(mprocs.yaml)* | registry, gateway | AES-256 root key wrapping per-workspace keys — encrypts skill bodies (ADR-0062) **and** partner integration credentials (ADR-0070). 64 hex chars. **Required on registry (panics if unset). 🔴 Lose or change this and every encrypted value at rest is permanently unreadable — see [Blast radius](#blast-radius--what-loss-actually-costs).** |
| `COLLECTIVE_SIGNING_KEY_PEM` | **✓** | made by `make dev-keys` *(mprocs.yaml)* | gateway, notifier | Collective signing key; mints/verifies the call-tokens that authenticate the notifier→gateway dispatch hop + partner-runtime (ADR-0028/0031/0038). RSA private key, PEM: `openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048`. **Required: gateway and notifier do not start if it is unset.** |
| `COLLECTIVE_SIGNING_PRIVATE_KEY` | **✓** | unset | registry | Ed25519 bundle-signing private key (NFR12): 64 bytes (seed + public key), hex. Bundles served unsigned if absent. See [the bundle-signing keypair](#the-bundle-signing-keypair). |
| `COLLECTIVE_SIGNING_PUBLIC_KEY` | — | unset | registry | Ed25519 bundle-signing public key (NFR12): 32 bytes, hex, derived from the private key. Public — safe to expose. |

> The two shared trust keys (`COLLECTIVE_ROOT_KEY`, `COLLECTIVE_SIGNING_KEY_PEM`) **must match across
> services** — see [§2](#2-shared-trust-material--what-must-match).

#### The bundle-signing keypair

Optional. Set both values or neither. The private key is the 64-byte Ed25519 seed followed by the
public key, in hex; the public key is those last 32 bytes. Random hex does not work: the registry
refuses to start on a wrong length or a pair that does not match.

The commands need OpenSSL 3. The `/usr/bin/openssl` that ships with macOS is LibreSSL, which has no
Ed25519: use Homebrew's `openssl@3` there. They print the two lines for your env file, so run them
where the output is not logged.

```bash
(umask 077; openssl genpkey -algorithm ed25519 -out bundle-signing.pem)
SEED=$(openssl pkey -in bundle-signing.pem -outform DER | tail -c 32 | od -An -v -tx1 | tr -d ' \n')
PUB=$(openssl pkey -in bundle-signing.pem -pubout -outform DER | tail -c 32 | od -An -v -tx1 | tr -d ' \n')
if [ "${#SEED}-${#PUB}" = 64-64 ]; then
  printf 'COLLECTIVE_SIGNING_PRIVATE_KEY=%s%s\nCOLLECTIVE_SIGNING_PUBLIC_KEY=%s\n' "$SEED" "$PUB" "$PUB"
else echo 'no key made: is openssl OpenSSL 3?' >&2; fi
rm -f bundle-signing.pem; unset SEED PUB
```

#### Blast radius — what loss actually costs

Secrets are **not** equal. Losing most of them is a brief disruption; losing one is permanent data
destruction. Know which is which before you touch any of them.

| Secret | If lost or changed | Severity |
|---|---|---|
| **`COLLECTIVE_ROOT_KEY`** | **Irrecoverable.** It wraps every per-workspace key in `workspace_keys`. Lose it, change it without re-wrapping, or let the gateway silently mint an ephemeral one (var unset), and **every workspace key — and with it every skill body and every partner integration credential — becomes permanently undecryptable.** The ciphertext is dead; there is no recovery, no reset, no support path. | 🔴 **Catastrophic** |
| `DATABASE_URL` (password) | Access lost until you reset the DB password — but the *data* is intact. (Losing the **database itself** is a separate disaster; that's your backup/PITR story, not this var.) | 🟠 Disruptive |
| `COLLECTIVE_SIGNING_KEY_PEM` | Generate a new one on gateway + notifier. Partner runtimes re-fetch the JWKS; short-lived call-tokens reissue. **Nothing at rest is lost.** | 🟡 Reissuable |
| `COLLECTIVE_SIGNING_PRIVATE_KEY` | Generate a new keypair and re-sign bundles. **Nothing at rest is lost.** | 🟡 Reissuable |
| `ANTHROPIC_API_KEY`, `SLACK_BOT_TOKEN` | Reissue at the provider. | 🟢 Trivial |

**Because of the red row:** `COLLECTIVE_ROOT_KEY` must be **generated once, backed up in a secret
manager / escrow, and never rotated except via the [re-wrap procedure](/runbooks/dev/dev-setup.md#key-rotation-collective_root_key).**
A lost backup of this one value = total, unrecoverable loss of everything encrypted at rest. This is
also why the gateway must carry the *same* value as the registry and never fall back to an ephemeral
key (see [§2](#2-shared-trust-material--what-must-match)).

### B. Database & identity

| Variable | Secret | Dev default | Used by | What it is |
|---|---|---|---|---|
| `DATABASE_URL` | **✓** | `postgres://collective:dev@localhost:5432/collective?sslmode=disable` | all data services | Sole datastore. **The connection string carries the DB password.** Prod: real creds + `sslmode=require`. |
| `OIDC_ISSUER_URL` | — | `http://localhost:8080/realms/c0` | gateway, registry, meter, web, concierge | Keycloak realm issuer (public URL). |
| `OIDC_AUDIENCE` | — | `collective-platform` | gateway, registry, meter, web, concierge | Expected JWT audience (identifier). |
| `OIDC_CLIENT_ID` | — | `collective-platform` | web | Public PKCE client id. |
| `COLLECTIVE_ISSUER` | — | `http://localhost:7100` | registry | The `iss` asserted on collective-signed tokens (call-tokens + member tokens). **Must equal `GATEWAY_PUBLIC_URL`** — the registry cross-checks the gateway at boot and refuses to start on skew (#218). |
| `COLLECTIVE_JWKS_BASE_URL` | — | unset → fetch from issuer | registry | Internal base URL for fetching the gateway's JWKS (`http://gateway:7100` in compose) so registry boot doesn't route through Caddy/ACME. |

### C. LLM (optional)

| Variable | Secret | Dev default | Used by | What it is |
|---|---|---|---|---|
| `ANTHROPIC_API_KEY` | **✓** | unset → canned responses | gateway, concierge | Anthropic API key. Enables live calls; canned Phase-1 responses when unset. |
| `ANTHROPIC_MODEL` | — | built-in default | gateway | Override the model id. |

### D. Channels — email & Slack (optional)

| Variable | Secret | Dev default | Used by | What it is |
|---|---|---|---|---|
| `SLACK_BOT_TOKEN` | **✓** | unset | gateway, notifier | Collective-level Slack bot token. |
| `SLACK_API_BASE` | — | `https://slack.com/api` (notifier); unset (gateway) | gateway, notifier | Slack API base. Collective-level fallback — per-partner creds are preferred (ADR-0070). |

### E. Optional operator features

These enable capabilities that are **disabled by default** (the endpoint returns 404, indistinguishable from a missing route, until the token is set). Set them out-of-band in SSM or the env-file when you want to enable the feature.

| Variable | Secret | Dev default | Used by | What it is |
|---|---|---|---|---|
| `VERSION_PROBE_TOKEN` | **✓** | unset → 404 | web | Enables `GET /version?token=<value>` — returns `{"version","commit","branch"}` for the deployed build stamp. Disabled by default. |
| `RELEASE_ANNOUNCE_TOKEN` | **✓** | unset → 404 | gateway | Enables `POST /v1/internal/release-announce` — the CI fan-out endpoint that posts a release thread to every collective's MOTD forum. Disabled by default. **Must equal the GitHub Actions secret `ANNOUNCE_TOKEN`** set in the repository. |

#### Activating `RELEASE_ANNOUNCE_TOKEN`

The same token value must live in two places: the gateway's env-file (so it accepts the request) and the GitHub Actions secret (so CI can send it). Generate it once, write it to both.

> **Which layout is this box on?** `ENV_LAYOUT=split` is the three-layer box layout (ADR-0163). On `split`, `fetch-secrets.sh`'s `fetch_ssm_split()` writes each channel's
> env-file (`prod.env` / `edge.env`) from an **explicit key allowlist**, not a blind copy of
> everything under the SSM prefix — writing the param to SSM alone does **not** get it onto the
> box. If you add a *new* optional-feature variable in this section, it must also be added to
> that allowlist in `infra/prod/fetch-secrets.sh` (`fetch_ssm_split`), or every deploy will keep
> silently writing an env-file without it, no matter how many times step 4 below is re-run. Check the
> allowlist first when a new variable does not reach the box.

**1. Generate**
```sh
TOKEN=$(openssl rand -hex 32)
```

**2. Write to SSM** (AWS; adapt for `SECRET_SOURCE=file` — add the line to the relevant env-file directly)
```sh
aws ssm put-parameter --region us-east-1 \
  --name /collective/prod/RELEASE_ANNOUNCE_TOKEN \
  --type SecureString --key-id alias/collective-secrets \
  --value "$TOKEN"
```
For the edge channel's pre-release announcements (ADR-0169), also write
`/collective/prod/RELEASE_ANNOUNCE_TOKEN_EDGE` — note the SSM param is suffixed `_EDGE` (it still
lives under the shared `/collective/prod` prefix, alongside every other SSM-sourced secret) even
though it lands as edge's own `RELEASE_ANNOUNCE_TOKEN` inside `edge.env`.

**3. Write to GitHub Actions** — repo Settings → Secrets and variables → Actions. Confirm you are
in `eyelock/collective`. New repository secret:
- Name: `ANNOUNCE_TOKEN` (prod), or `ANNOUNCE_TOKEN_EDGE` (edge, optional)
- Value: same `$TOKEN`

Also set the companion URL(s) as repository **variables**, not secrets — Actions/Settings has two
separate tabs, "Secrets" and "Variables", and the release workflow reads
`${{ vars.ANNOUNCE_GATEWAY_URL }}` (the `vars.` namespace). Creating it under "New repository
**secret**" instead produces something with the right name in the wrong namespace — `vars.X`
resolves to an empty string, the step silently skips, and nothing in the UI flags the mismatch.
Use the CLI to avoid the ambiguity:
```sh
gh variable set ANNOUNCE_GATEWAY_URL --repo eyelock/collective --body "https://c1.collectives.eyelock.net"
gh variable set ANNOUNCE_GATEWAY_URL_EDGE --repo eyelock/collective --body "https://c0.collectives.eyelock.net"   # optional
```
There is **no separate gateway subdomain** — Caddy path-routes `/v1/*` to the gateway on the same
host that serves the web UI, so the value is just the collective's public URL. Confirm the actual
hostname against `COLLECTIVES_MANIFEST` in SSM rather than assuming it, since it's derived
per-installation from `INSTALLATION_DOMAIN` + the primary collective's slug.

**4. Redeploy the gateway** so it picks up the new env-file value. **Prefer re-running the existing,
tested `deploy.sh` for the currently-running tag** over hand-rolling `docker compose` — a manual
`fetch-secrets.sh` + `docker compose up` skips `render-config.sh --merge`, which is what
re-derives `GATEWAY_PUBLIC_URL`/OIDC/Caddy-host config that a previous deploy wrote into the
channel env-file; `fetch-secrets.sh` **overwrites the whole env-file** from its SSM allowlist, so
without the merge step the gateway restarts missing that canonical block (see #241 self-heal).
`deploy.sh` runs fetch-secrets → render-config --merge → compose up → health-check, in that order,
atomically:

```sh
# split layout (ADR-0163) — find the tag currently live on that channel first
ssh -i ~/.ssh/collective_deploy deploy@<box-ip> 'cat /opt/collective/prod.VERSION'
ssh -i ~/.ssh/collective_deploy deploy@<box-ip> \
  'sudo SECRET_SOURCE=ssm ENV_LAYOUT=split /opt/collective/deploy.sh --channel prod <tag-from-above>'
```
Same pattern with `--channel edge` and `edge.VERSION` for the edge box.

If you must do it by hand (e.g. rehearsing the split layout locally, no live channel to redeploy),
mirror what `deploy.sh` actually does — **not** the legacy `compose.yml`, which split-layout boxes
don't use:
```sh
SECRET_SOURCE=ssm ENV_LAYOUT=split infra/prod/fetch-secrets.sh
infra/prod/render-config.sh --channel prod --merge /etc/collective/prod.env > /tmp/prod.env.healed \
  && cat /tmp/prod.env.healed > /etc/collective/prod.env
docker compose -f /opt/collective/compose.channel.yml -p collective-prod \
  --env-file /etc/collective/prod.env up -d --no-deps --force-recreate gateway
```
`--force-recreate` is deliberate: an env-file content change doesn't always trip compose's own
change-detection, so `up -d` alone can silently no-op and leave the old (tokenless) container
running.

(The pre-ADR-0163 single-layout code path — `SECRET_SOURCE=ssm` without `ENV_LAYOUT=split`, or
`SECRET_SOURCE=file` with the plain `compose.yml` — is **not** dead: it's still exercised by the
acceptance/verify/drill single-box rehearsal rigs (`env.acceptance`, `env.verify-b4`,
`env.drill.example`, `restore-drill.sh`). It's just not what an AWS prod/edge box runs, which
is exclusively `ENV_LAYOUT=split` per `infra/terraform/providers/aws`'s cloud-init.)

**5. Verify** — **do not use a wrong bearer token as the check.** `handleReleaseAnnounce`
(`services/gateway/handlers_announce.go`) returns `404` for BOTH an unset token AND a wrong
token — deliberately indistinguishable, by design, matching the `/version` probe pattern. There is
no `401` state to look for; a wrong-token request will always 404 whether or not the real token is
configured correctly, and testing against it proves nothing. The only valid check is the **real** token:
```sh
TOKEN=$(aws ssm get-parameter --region us-east-1 --name /collective/prod/RELEASE_ANNOUNCE_TOKEN --with-decryption --query Parameter.Value --output text)
curl -s -X POST https://c1.collectives.eyelock.net/v1/internal/release-announce \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"tag":"v0.0.0-pipeline-test","body":"Test post — safe to delete."}'
```
Expect `{"posted":N,"skipped":M}` (N ≥ 1 for a healthy collective with an MOTD forum) — and check the
collective's Announcements forum for the resulting thread. A `404` here with the *real* token means
something is actually wrong — check the SSM allowlist note above first.

**If you need to confirm what's actually in a running container's env** (not just the file), don't
use `docker exec <container> env` — the gateway image is minimal/distroless and has no shell
utilities (`env`, `printenv`, etc. all fail with `executable file not found in $PATH`, which silently
looks like "the var is empty" if you only check the exit code). Use `docker inspect` instead, which
reads the container's configured env directly without executing anything inside it:
```sh
docker inspect <container> --format '{{json .Config.Env}}' | tr ',' '\n' | grep RELEASE_ANNOUNCE_TOKEN
```

The announce job in the release workflow will now post to all collective MOTD forums on the next stable tag. Pre-release tags (`-rc.N`, `-beta.N`) post to the edge channel only once its own pair is configured — see ADR-0169.

#### Activating `VERSION_PROBE_TOKEN`

> **This does not work on a split-layout box** (ADR-0163, which is what an AWS box runs).
> `fetch-secrets.sh` writes no `VERSION_PROBE_TOKEN` into either channel's env-file, so the token
> never reaches web, even if it is stored in SSM. A line added to an env-file by hand is lost when
> the next deploy rewrites the file from SSM.

On a single-stack box with `SECRET_SOURCE=file`, add the token to the env-file and redeploy the tag
that is already running:

```sh
# On the box:
echo "VERSION_PROBE_TOKEN=$(openssl rand -hex 32)" | sudo tee -a /etc/collective/env >/dev/null
sudo SECRET_SOURCE=file /opt/collective/deploy.sh "$(cat /opt/collective/VERSION)"
```

Probe with: `curl "https://your-web-host/version?token=$TOKEN"`, where `$TOKEN` is the value in the
env-file.

### F. Service URLs & ports

**None of these carry a credential** — all default to localhost; override only for non-localhost deploys.

These follow a **three-role convention** (ADR-0155); they only collapse to one `localhost:<port>`
value in dev:

- **`*_PORT`** — the port the service binds locally.
- **`*_URL`** — the base URL *other services* use to reach it (service-to-service, internal mesh).
  Present only for services that receive peer calls.
- **`*_PUBLIC_URL`** — the *externally-reachable* base URL, used only where the address is embedded
  into something that leaves the system: the gateway's JWKS issuer claim (security-critical — see
  below), webhook callback URLs, notification deep-links, git-bundle source URLs, and the address
  MCP clients use to reach concierge and meter. Present only for services that embed their own address.

In production `*_URL` (internal mesh) and `*_PUBLIC_URL` (public ingress) legitimately differ.

> **Gateway-issuer security constraint:** `GATEWAY_PUBLIC_URL` is written as the `iss` claim in
> every collective-signed JWT. Partner runtimes verify tokens by fetching
> `{GATEWAY_PUBLIC_URL}/v1/.well-known/jwks.json` — if that URL is unreachable from the verifier's
> network, all partner-runtime dispatch fails silently. **Always set `GATEWAY_PUBLIC_URL` to the
> URL that external verifiers can reach.** Never derive it from `GATEWAY_PORT` alone.

| Variable | Dev default | Used by | What it is |
|---|---|---|---|
| `GATEWAY_PORT` | `7100` | gateway | Listen port. |
| `GATEWAY_URL` | `http://localhost:7100` | notifier, web, concierge | Gateway base URL (peer calls). |
| `GATEWAY_PUBLIC_URL` | `http://localhost:7100` | gateway, web | Externally-reachable gateway base (webhook URLs + the signer's issuer). See security constraint above. In dev, `make dev-tunnel` (or `COLLECTIVE_TUNNEL=1\|<reserved-domain> make dev`) auto-detects a running ngrok tunnel and feeds the URL to the **web pane only** — display, never the issuer. |
| `REGISTRY_PORT` | `7101` | registry | Listen port. |
| `REGISTRY_URL` | `http://localhost:7101` | gateway, meter, web, concierge | Registry base URL. |
| `REGISTRY_PUBLIC_URL` | `http://localhost:7101` | registry | Externally-reachable registry base (marketplace.json, git-bundle URLs). |
| `REGISTRY_GIT_URL` | derived from `REGISTRY_URL` | web | Public base for git bundle endpoints. |
| `METER_PORT` | `7300` | meter | Listen port. |
| `METER_URL` | `http://localhost:7300` | web, concierge | Meter base URL (internal peer calls). |
| `METER_PUBLIC_URL` | `http://localhost:7300` | mcp-stdio, collective-mcp | Externally-reachable meter base (MCP adapter tool calls). Defaults to `METER_URL` when unset. |
| `NOTIFIER_PORT` | `7400` | notifier | Listen port. |
| `WEB_PORT` | `7500` | web | Listen port. |
| `WEB_PUBLIC_URL` | `http://localhost:7500` | notifier, web | Used in notification deep-links. |
| `CONCIERGE_PORT` | `7200` | concierge | Listen port. |
| `CONCIERGE_REFUSED_LIMIT` | `60` | concierge | Refused requests one address may make in a window before it is answered `429`. A value that is not a positive whole number is ignored. |
| `CONCIERGE_REFUSED_WINDOW_SECONDS` | `60` | concierge | Length of that window, in seconds. |
| `CONCIERGE_URL` | `http://localhost:7200` | web | Concierge base URL (internal peer calls). |
| `CONCIERGE_PUBLIC_URL` | `http://localhost:7200` | mcp-stdio, collective-mcp | Externally-reachable concierge base (MCP adapter tool calls). Defaults to `CONCIERGE_URL` when unset. |
| `COLLECTIVE_MCP_URL` / `COLLECTIVE_MCP_PORT` | localhost defaults | concierge | MCP adapter location. |
| `DOCS_DIR` | `../../docs` | web | Help-drawer docs path. |
| `DEMAND_RETENTION_SWEEP_SECONDS` | `5` *(mprocs.yaml)* / `3600` (code) | logger | Retention sweep cadence. |

`mock-runtime` (`:7600`) is a **dev/test stand-in only — never deploy it.** It reads `GATEWAY_ISSUER`,
`GATEWAY_JWKS_URL`, `MOCK_RUNTIME_PORT`, `MOCK_RUNTIME_PUBLIC_URL`.

### G. Outbound fetches

| Variable | Secret | Dev default | Used by | What it is |
|---|---|---|---|---|
| `OUTBOUND_ALLOWED_HOSTS` | — | `127.0.0.1,localhost` (dev and CI scripts) | gateway, registry, notifier | Comma-separated host names or IP addresses, without ports, that may be fetched although their address is internal. **Empty by default; leave it empty in production** unless members need one of your own internal servers (git, calendar, agent runtime, object store, mail and so on). |

Members supply the addresses of skill imports, calendars, Jira, GitHub and Slack integrations, agent
runtimes, S3 stores and mail servers (SMTP and IMAP). So the registry, gateway and notifier refuse to
connect to loopback, private, link-local, shared (`100.64.0.0/10`), unique-local, unspecified,
multicast and broadcast addresses. Proxy settings are ignored for these connections, so the three
services need a direct route to the hosts they reach. Listing a host here lets every member reach it,
on any port. A name is matched as it is written in the address: listing `127.0.0.1` does not permit
`localhost`.

Addresses that the operator configures (`GITHUB_API_BASE`, `SLACK_API_BASE`, the platform's own
service URLs) are not checked.

---

## 2. Shared trust material — what must match

Two keys are shared across services and must be **identical** on each. Get them wrong and the symptom
is usually a silent decrypt/verify failure, not a clean error.

| Variable | Must be identical on | What breaks otherwise |
|---|---|---|
| `COLLECTIVE_ROOT_KEY` | registry + gateway | They share the `workspace_keys` table. Mismatched values mean whichever service wrote a workspace's key first wins; the other can't unwrap it — skill bodies **or** partner integration credentials become undecryptable. |
| `COLLECTIVE_SIGNING_KEY_PEM` | gateway + notifier (+ partner runtimes verify it) | The notifier→gateway dispatch hop and partner-runtime dispatch fail call-token verification against the gateway's JWKS. |

The dispatch hop authenticates with a **signed call-token** (ADR-0028/0031/0038): the notifier mints
one per request asserting the verified sender, and the gateway verifies it against its own JWKS. Both
sides must therefore load the same `COLLECTIVE_SIGNING_KEY_PEM`, signed with the gateway's public
issuer so the issuer claim verifies.

---

## 3. What each service reads

Every service draws from the shared catalog above — this section is just the mapping plus each
service's role. Defaults and formats live in the catalog; nothing is redefined here.

### registry (:7101) — credential root of trust
**Reads:** `DATABASE_URL`, `COLLECTIVE_ROOT_KEY` *(required — panics if unset)*, `OIDC_ISSUER_URL`,
`OIDC_AUDIENCE`, `COLLECTIVE_ISSUER`, `COLLECTIVE_JWKS_BASE_URL`, `REGISTRY_PORT`, `REGISTRY_PUBLIC_URL`,
`COLLECTIVE_SIGNING_PRIVATE_KEY`, `COLLECTIVE_SIGNING_PUBLIC_KEY`, `OUTBOUND_ALLOWED_HOSTS`
*(optional — see §G)*.
Agents/ACLs/workspaces/RBAC + skill encryption + bundle signing. **Bring it up first** — it creates
the `workspace_keys` rows the gateway later reads.

### gateway (:7100) — sole token minter + dispatch path
**Reads:** `DATABASE_URL`, `COLLECTIVE_ROOT_KEY` *(match registry)*, `COLLECTIVE_SIGNING_KEY_PEM`
*(match notifier)*, `REGISTRY_URL`, `OIDC_ISSUER_URL`, `OIDC_AUDIENCE`,
`GATEWAY_PORT`, `GATEWAY_PUBLIC_URL`, `ANTHROPIC_API_KEY`, `ANTHROPIC_MODEL`, `SLACK_API_BASE`,
`SLACK_BOT_TOKEN`, `RELEASE_ANNOUNCE_TOKEN` *(optional — see §E)*, `OUTBOUND_ALLOWED_HOSTS` *(optional — see §G)*.
JWT validation + ACL resolution + agent invocation + outbox writes + the internal-dispatch endpoint.

### notifier (:7400) — projections + inbound dispatch + outbound channels
**Reads:** `DATABASE_URL`, `GATEWAY_URL`, `GATEWAY_PUBLIC_URL`, `COLLECTIVE_ID`,
`COLLECTIVE_SIGNING_KEY_PEM` *(match gateway)*,
`SLACK_API_BASE`, `SLACK_BOT_TOKEN`, `WEB_PUBLIC_URL`, `OUTBOUND_ALLOWED_HOSTS` *(optional — see §G)*, plus expiry knobs
(`REVIEW_EXPIRY`, `CONSULTANCY_PROPOSAL_EXPIRY`, `EXPIRY_TICK_INTERVAL`).
Email delivery and IMAP inbound are configured via the collective's designated
notification sender integration (ADR-0102 §6) — no env-var SMTP/IMAP credentials.
Projects interactions → notifications; sends to external channels; sends inbound email that carries the
`X-Collective-Subject-ID` header to the gateway.

### meter (:7300)
**Reads:** `DATABASE_URL`, `OIDC_ISSUER_URL`, `OIDC_AUDIENCE`, `REGISTRY_URL`, `METER_PORT`.
Projects interactions → usage_aggregates. No secrets of its own.

### logger (no port)
**Reads:** `DATABASE_URL`, `DEMAND_RETENTION_SWEEP_SECONDS`.
Drains outbox → interactions. No secrets.

### web (:7500)
**Reads:** `OIDC_ISSUER_URL`, `OIDC_AUDIENCE`, `OIDC_CLIENT_ID`, `REGISTRY_URL`, `GATEWAY_URL`,
`GATEWAY_PUBLIC_URL`, `METER_URL`, `CONCIERGE_URL`, `REGISTRY_GIT_URL`, `WEB_PORT`, `WEB_PUBLIC_URL`,
`DOCS_DIR`, `VERSION_PROBE_TOKEN` *(optional — see §E)*.
Server-rendered UI proxy. Holds no secrets beyond the optional probe token.

### concierge (:7200, TypeScript)
**Reads:** `DATABASE_URL`, `GATEWAY_URL`, `REGISTRY_URL`, `OIDC_ISSUER_URL`,
`OIDC_AUDIENCE`, `ANTHROPIC_API_KEY`, `CONCIERGE_PORT`, `COLLECTIVE_MCP_URL`, `COLLECTIVE_MCP_PORT`,
`CONCIERGE_REFUSED_LIMIT` and `CONCIERGE_REFUSED_WINDOW_SECONDS` *(both optional)*.
MCP discovery + brokerage; validates JWTs independently (defence in depth).

### collective-mcp (:7201, TypeScript)
**Reads:** `DATABASE_URL`, `OIDC_ISSUER_URL`, `OIDC_AUDIENCE`, `COLLECTIVE_MCP_PORT`,
`CONCIERGE_PUBLIC_URL` (falls back to `CONCIERGE_URL`), `METER_PUBLIC_URL` (falls back to `METER_URL`).
MCP HTTP adapter; routes tool calls to concierge + meter.

### mcp-stdio (TypeScript, stdio adapter)
**Reads:** `CONCIERGE_PUBLIC_URL` (falls back to `CONCIERGE_URL`),
`METER_PUBLIC_URL` (falls back to `METER_URL`), `COLLECTIVE_TOKEN`, `COLLECTIVE_CONFIG_DIR`.
Spawned by MCP clients; routes tool calls over stdio to concierge + meter.

### mock-runtime (:7600) — dev/test only, never deploy
**Reads:** `GATEWAY_ISSUER`, `GATEWAY_JWKS_URL`, `MOCK_RUNTIME_PORT`, `MOCK_RUNTIME_PUBLIC_URL`.

---

## 4. Bring-up order

1. **Infrastructure** — Postgres + Keycloak, then apply migrations (`tools/migrate`). Everything
   needs the DB; most services need Keycloak's OIDC.
2. **registry** — `DATABASE_URL`, `COLLECTIVE_ROOT_KEY`, OIDC. Refuses to start without the root key.
3. **gateway** — the **same** `COLLECTIVE_ROOT_KEY`, plus `COLLECTIVE_SIGNING_KEY_PEM`, `REGISTRY_URL`, OIDC.
4. **logger, meter, notifier** — DB + peer URLs; give the notifier the **same** `COLLECTIVE_SIGNING_KEY_PEM` as the gateway.
5. **concierge** — DB, peer URLs, OIDC.
6. **web** — OIDC client config + peer URLs. Last, since it fans out to everything else.

Validate each tier with `tools/sensors/web-health.sh` before moving on.

---

## 5. Production checklist

- [ ] 🔴 `COLLECTIVE_ROOT_KEY` generated once (`openssl rand -hex 32`), identical on registry + gateway, and **backed up in a secret manager / escrow** — losing this one value permanently destroys everything encrypted at rest ([Blast radius](#blast-radius--what-loss-actually-costs)).
- [ ] A rotation plan for `COLLECTIVE_ROOT_KEY` that **re-wraps every `workspace_keys` row** — now an executable, fail-safe procedure with `tools/rewrap-root-key` (see [§6 Rotating COLLECTIVE_ROOT_KEY](#rotating-collective_root_key-the-re-wrap)). Never rotate by just swapping the value.
- [ ] `COLLECTIVE_SIGNING_KEY_PEM` generated once, identical on gateway + notifier, in a secret manager.
- [ ] `DATABASE_URL` uses a real password and `sslmode=require`.
- [ ] OIDC issuer/audience point at the production Keycloak realm.
- [ ] All `*_PUBLIC_URL` values are the externally-reachable hostnames — including `CONCIERGE_PUBLIC_URL` and `METER_PUBLIC_URL` if MCP clients connect via a different host than internal services.
- [ ] Everything under `/v1/internal/` is **not publicly routable**, except `/v1/internal/release-announce`, which the release workflow calls from outside (ADR-0031 invariant 4). The shipped `infra/prod/caddy/*-routes.conf` files do this, and any new `<slug>-routes.conf` must carry the same rule. A running Caddy picks up a changed route file only after `caddy reload` or a restart. Check from outside: `curl -s -o /dev/null -w '%{http_code}\n' -X POST https://<collective-host>/v1/internal/dispatch` prints `404` (a `401` means the request reached the gateway).
- [ ] `mock-runtime` is **not** deployed.

---

## 6. Secret source: SSM on AWS — env-file everywhere (ADR-0101)

The env-file at `/etc/collective/env` is the *interface* every service reads; how it
gets **populated** is a swappable **secret source**, chosen by one switch the boot
shim (`infra/prod/fetch-secrets.sh`) reads:

| `SECRET_SOURCE` | Where the values come from | Default for |
|---|---|---|
| `file` | The env-file + the signing-PEM file are already on the box (hand-populated / escrowed). The shim only validates them and locks perms to `0600`. | Hetzner, local, anything portable |
| `ssm` | Fetched from AWS SSM Parameter Store (SecureString, KMS-decrypted) via the box's IAM instance role. The shim writes the env-file (`0600`) and the signing-PEM key-file (`0600`). | AWS |

`deploy.sh` runs the shim **before** `compose up`, then exports the multi-line
`COLLECTIVE_SIGNING_KEY_PEM` from its key-file so compose can interpolate it into
gateway + notifier (a docker `env_file` holds single-line `KEY=value` only, so it
cannot carry a multi-line PEM). **No service knows which source filled the
env-file** — `SECRET_SOURCE` is the portability escape hatch.

### AWS setup (`SECRET_SOURCE=ssm`)

The OpenTofu aws module (`infra/terraform/providers/aws`, with `enable_ssm = true`)
provisions the secret **infrastructure** under one prefix (`/collective/prod` by
default) — but **not** the secret values (ADR-0110):

- a **customer-managed KMS key** wrapping the SecureString params;
- the box's **IAM instance role + profile**, granting `ssm:GetParameters*` on that
  prefix and `kms:Decrypt` on that key **only**. This — the machine's own identity
  plus KMS — is the boot trust root; there is **no bootstrap secret on the box**.

The boot-trust **values** (`COLLECTIVE_ROOT_KEY`, `COLLECTIVE_SIGNING_KEY_PEM`,
`POSTGRES_PASSWORD`, `KEYCLOAK_ADMIN_PASSWORD`, `PGBACKREST_REPO1_CIPHER_PASS`, the
6 demo passwords, and optional `ANTHROPIC_API_KEY` / `GITHUB_DEPLOY_TOKEN`) are
written **out-of-band** with `aws ssm put-parameter` under that KMS key — **never**
via a tofu variable (#249, ADR-0110), so a missing local file can never plan a
secret's deletion. For a fresh box,
`infra/prod/gen-secrets.sh` generates and `put-parameter`s them all in one go (run
it *after* `tofu apply` creates the KMS key). For by-hand / rotation, the exact
per-secret command is catalogued in `secrets.auto.tfvars.example`. `DESIRED_VERSION`
is a plain String owned by the release process, also via put-parameter.

Then set `SECRET_SOURCE=ssm` (and `SSM_PREFIX` if non-default) in the box's
environment so `deploy.sh` fetches from SSM. The env-file values still need
`sslmode=require` to presume a TLS-serving Postgres (wired in the DB/TLS slice).

> **Box prerequisites for `ssm` mode:** the shim needs `awscli` and `jq` on the
> box (it fails loudly if either is absent). The shared cloud-init bootstrap stays
> provider-agnostic (ADR-0076) and installs neither — add them via an AWS-specific
> provisioning step or before the first `ssm` deploy. No IAM keys are needed: the
> box authenticates with its instance role.

### Rotating `COLLECTIVE_ROOT_KEY` (the re-wrap)

> 🔴 **Do not run this on a split-layout box** (ADR-0163: an infra layer with prod and edge
> channels, which is what an AWS box runs). Both channels get the same `COLLECTIVE_ROOT_KEY` but
> keep separate databases (`collective_prod`, `collective_edge`). These steps re-wrap one database
> at most, so promoting the new root leaves the other channel's encrypted data unreadable, for good
> once the old root is destroyed (step 7). Step 3 also rewrites `/etc/collective/env` without
> `INSTALLATION_DOMAIN`, which `autoupdate.sh` needs. There is no rotation procedure for the split
> layout yet. The steps below are for a single-stack box only.

🔴 **Never** rotate by swapping the value — that orphans every `workspace_keys` row
and permanently destroys everything encrypted at rest. Rotation **re-wraps** every
row from the old root to a new one, atomically, with the shipped tool
`tools/rewrap-root-key` (`collective-rewrap-root-key` image). Both roots must be
present during the window.

1. **Generate** the new root and escrow it next to the old: `openssl rand -hex 32`.
2. **Publish** it alongside the live key — write it out-of-band (ADR-0110), no tofu:
   ```sh
   aws ssm put-parameter --region us-east-1 --name /collective/prod/COLLECTIVE_ROOT_KEY_NEW \
     --type SecureString --key-id alias/collective-secrets --value "<new 64-hex root>"
   ```
3. **Refresh** the box env-file so it carries both — re-run the shim:
   `SECRET_SOURCE=ssm infra/prod/fetch-secrets.sh`. The env-file now holds
   `COLLECTIVE_ROOT_KEY` (old) **and** `COLLECTIVE_ROOT_KEY_NEW` (new).
4. **Quiesce the writers** so no new key is wrapped with the old root mid-rotation:
   `docker compose -f /opt/collective/compose.yml --env-file /etc/collective/env stop gateway registry`.
5. **Rehearse, then commit** on the box (Postgres is on the compose network, not
   published — run the tool as a one-shot container on that network):

   ```sh
   NET=collective-prod_default
   IMG=ghcr.io/eyelock/collective-rewrap-root-key:<tag>
   docker run --rm --network "$NET" --env-file /etc/collective/env "$IMG" --dry-run   # verifies; changes nothing
   docker run --rm --network "$NET" --env-file /etc/collective/env "$IMG" --yes       # one transaction, fail-loud
   ```

   The tool unwraps each row with the old root, re-wraps with the new, verifies a
   decrypt round-trip, and commits — or rolls the **whole** table back on any error
   (never a partial, half-readable state).
6. **Cut over**: promote new → live — out-of-band (ADR-0110), no tofu:
   ```sh
   aws ssm put-parameter --region us-east-1 --name /collective/prod/COLLECTIVE_ROOT_KEY \
     --type SecureString --key-id alias/collective-secrets --value "<new root>" --overwrite
   aws ssm delete-parameter --region us-east-1 --name /collective/prod/COLLECTIVE_ROOT_KEY_NEW
   ```
   then re-run the shim and `docker compose … up -d gateway registry` (now reading
   the new root).
7. **Verify** the app still decrypts (open an encrypted skill / an integration),
   then **retire** the old: `COLLECTIVE_ROOT_KEY_NEW` is already gone (step 6);
   destroy the escrowed *old* value last, after a confidence window.

If anything fails **before** the step-6 cutover, the data is still under the OLD
root and the services still hold it — restart gateway + registry and you are back
to the starting state, nothing lost.

## References

- [dev-setup.md](/runbooks/dev/dev-setup.md) — the local `make dev` path + root-key rotation
- ADR-0101 (secret-source is a detail — SSM on AWS, env-file interface, root-key rotation) · ADR-0075 / ADR-0076 (cloud target + the env-file interface) · ADR-0083 (provider-is-a-detail)
- ADR-0155 (service-addressing convention — PORT / URL / PUBLIC_URL)
- ADR-0062 (per-workspace encryption) · ADR-0070 (partner integration credentials)
- ADR-0028 / ADR-0031 / ADR-0038 (service-to-service trust, call-tokens, dispatch hop) · ADR-0032 (gateway as sole minter)
- NFR12 (signed plugin bundles)
