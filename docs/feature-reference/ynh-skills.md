# Tutorial 41 — Skills + YNH Integration

**E2E:** `tests/e2e/41-ynh-skills.sh`  
**ADR:** [0062](../architecture/adr/0062-collective-plugin-model-skills-and-ynh-integration.md), [0081](../architecture/adr/0081-skill-spec-conformance.md)  
**PRD:** FR65, FR3, NFR6, NFR8, NFR12

---

## What this covers

This tutorial introduces the **Plugin/Skill model** (Track D, ADR-0062): how to package
domain knowledge as encrypted skill bodies, attach them to agents, and pull the whole
plugin down locally via `ynh install`.

The model introduced here:

| Concept | What it is |
|---------|-----------|
| **Plugin** | Unit of ownership — groups agents + skills under a workspace |
| **Skill** | Encrypted instruction body stored in [SKILL.md format](https://agentskills.io/specification) |
| **PAT** | Personal Access Token — long-lived credential for git endpoint auth |
| **Bundle** | Synthetic git repo assembled on-demand from live DB state |

---

## Prerequisites

- A running dev stack (`make dev`).
- `COLLECTIVE_ROOT_KEY` set in `.env` (see `docs/runbooks/dev/dev-setup.md`).
- `COLLECTIVE_SIGNING_PRIVATE_KEY` + `COLLECTIVE_SIGNING_PUBLIC_KEY` set for bundle signing.
- `git` and `ynh` installed locally. The commands in step 6 were checked with ynh 0.19.0.
- For `ynh install`, a registry served over `https`: ynh refuses `http://` addresses, so it
  cannot install from a plain `make dev` stack.
- For the by-hand checks in step 6, OpenSSL 3.

---

## Step 1 — Create a plugin

Bundles page with the Create a bundle form.

![Bundles page with the Create a bundle form](images/ynh-skills-plugins.png)

Bundle detail with the install command and plugin details.

![Bundle detail with the install command and plugin details](images/ynh-skills-plugin.png)

```bash
collective plugin create -name "property-advisor" -description "NZ property expertise"
# → {"id": "<plugin-id>", "name": "property-advisor", ...}
```

A plugin belongs to your default workspace (your username slug). Pass
`-workspace <slug>` to target a different workspace.

> **Web UI shortcut:** you don't have to create a plugin by hand. In the web app,
> open any agent's **Skills** tab — the "Get this agent locally" panel provisions a
> plugin for that agent automatically (named after the agent) and shows the
> `ynh install` command straight away. This CLI step is only needed if you want to
> name the plugin yourself or group several agents under one plugin.

```bash
collective plugin list
# → {"plugins": [{"id": "...", "name": "property-advisor", ...}]}
```

---

## Step 2 — Write and upload a skill

New skill wizard, step 1.

![New skill wizard, step 1](images/ynh-skills-newskill.png)

Skill editor, Frontmatter tab, with grade and scan badges.

![Skill editor, Frontmatter tab, with grade and scan badges](images/ynh-skills-skill-editor.png)

Skill editor, Contents tab.

![Skill editor, Contents tab](images/ynh-skills-skill-body.png)

Create a markdown file `property-law.md`:

```markdown
Search for and answer questions about New Zealand property law and market conditions.

## Key topics
- LIM reports and title searches
- Auction and tender processes

## Gotchas
- Regulations differ by council; always confirm the relevant territorial authority.
```

Upload it with frontmatter:

```bash
collective plugin skill create \
  -plugin "<plugin-id>" \
  -name "property-law" \
  -body-file property-law.md \
  -frontmatter '{"description":"NZ property law Q&A","license":"Proprietary","compatibility":["claude"]}'
# → {"id": "<skill-id>", "name": "property-law", "frontmatter": {...}}
```

The registry encrypts the body with the workspace's AES-256-GCM key before storing it.
The plaintext never leaves the server.

### What "valid" means (ADR-0081)

Every skill is checked against the [agentskills.io spec](https://agentskills.io/specification)
on save — the same rules a downstream YNH harness expects. The platform encodes this
conformance set once, in `libs/skillspec`.

- **Required:** a `name` and a `description`, and a non-empty body. The name must be
  lowercase letters, numbers, and single hyphens (e.g. `property-law`), 64 characters
  or fewer, and match the skill's directory; the description must be 1024 characters
  or fewer.
- **Auto-corrected:** a name that is only mechanically off — `Property Law`,
  `property_law` — is tidied to kebab-case (`property-law`) for you, not rejected.
- **Errors** (e.g. a missing description) are rejected with **400**, naming the field
  that needs fixing. **Warnings** (e.g. a description longer than ~130 characters, or
  an unrecognised frontmatter key) are accepted and returned alongside the saved skill.
- **Unknown frontmatter keys are kept, not rejected** — they round-trip verbatim
  (see "Frontmatter round-trips" below). You only get a warning so nothing is silent.

The same gate runs at **export**: a bundle that contains a non-conformant skill fails
with **422** and names the offending skill and field, rather than shipping a broken
`SKILL.md`. A signed bundle never carries a skill a harness would choke on.

---

## Step 3 — Attach the skill to an agent

Skill editor, Permissions tab listing agents that may use the skill.

![Skill editor, Permissions tab listing agents that may use the skill](images/ynh-skills-skill-perm.png)

```bash
# Get your agent's ID
collective workspace agent list

collective plugin skill attach -agent "<agent-id>" -skill "<skill-id>"
# → {"status": "ok"}
```

Detach when no longer needed:

```bash
collective plugin skill detach -agent "<agent-id>" -skill "<skill-id>"
```

---

## Step 4 — Issue a Personal Access Token

Personal access tokens page with the Create a token form.

![Personal access tokens page with the Create a token form](images/ynh-skills-tokens.png)

The git endpoint uses HTTP Basic auth — username is your Collective username,
password is a PAT.

```bash
collective workspace token create -name "my-laptop"
# → {"token": "cpt_<...>", "id": "...", ...}
```

**The token value is shown once only.** Copy it immediately.

Optional expiry:

```bash
collective workspace token create -name "ci-token" -expires "2027-01-01T00:00:00Z"
```

List and revoke:

```bash
collective workspace token list
collective workspace token revoke -id "<token-id>"
```

### Token scopes

A token has one scope, chosen when you make it:

| Scope | What it opens | End date |
|---|---|---|
| `workspace:read` (default) | The git address of your plugin bundles | Optional |
| `workspace:write` | The same | Optional |
| `evals:run` | Only four actions on the evals of a skill or agent: get the estimate, start a run, list the runs and read a run. Not the git address | Required, at most 90 days ahead |

An `evals:run` token is for a script or a CI job. It acts as you, so it runs only the evals you
may run, and a run it starts must state a maximum cost (`max_cost_usd`). Revoke it as any other
token.

The CLI reads it from `COLLECTIVE_TOKEN`: see
[Eval runs](../../clients/cli/README.md#eval-runs) for `collective eval run`, `list` and `show`.

> **Warning:** anyone who steals an `evals:run` token can start runs until it ends or you revoke
> it, and spend the money of whoever pays for runs. They can also read what a run stores: the
> answers and a copy of the agent's prompt. The maximum cost does not stop this, because whoever
> starts the run states it. There is no spending cap.

---

## Step 5 — Clone the bundle with ynh

Agent Skills tab listing enabled skills and the ynh install command.

![Agent Skills tab listing enabled skills and the ynh install command](images/ynh-skills-agent-skills.png)

Each plugin has its own address. Copy the install command from the plugin's page, or from the
page of an agent in it:

```bash
ynh install "https://<username>:<pat>@<registry-host>/git/<collective>/<workspace-slug>/<plugin-id>"
```

The address keeps working when the plugin is renamed. The older form, which ended at the
workspace, is refused with a message to copy the address from the plugin's page.

A token put in the address is stored in clear text: ynh keeps it in its install record and
cache. To avoid that, leave `<username>:<pat>@` out and let git's credential helper supply
them.

Or clone directly with git (useful for inspection):

```bash
git clone "https://<username>:<pat>@<registry-host>/git/<collective>/<workspace-slug>/<plugin-id>" bundle
```

Or download as a ZIP (no git required):

```bash
curl -u "<username>:<pat>" \
  "https://<registry-host>/git/<collective>/<workspace-slug>/<plugin-id>?format=zip" \
  -o bundle.zip
```

Unpack the ZIP into an empty folder. Unpacking over an earlier download leaves behind
files that the new bundle no longer has.

---

## What's in the bundle

```
.agents/harness/plugin.json          — YNH manifest: name, version, description
plugin.json                          — name, version and file lists, for ZIP users
AGENTS.md                            — primary agent identified, each agent's description
agents/<slug>.md                     — one per agent: YAML frontmatter (name, description) + system_prompt
skills/property-law/SKILL.md         — frontmatter + decrypted body
skills/property-law/scripts/.gitkeep
skills/property-law/references/.gitkeep
skills/property-law/assets/.gitkeep
CHECKSUMS.sha256                     — sha256 of every file
CHECKSUMS.sha256.sig                 — Ed25519 signature (NFR12)
```

ynh reads agents only as files directly in `agents/`. Agents whose names convert to the
same slug (`My Agent` and `my-agent`), or to an empty one, also take the end of their id,
so that each has its own file.

ynh only accepts a harness name made of letters, digits, `.`, `_` and `-` that starts
with a letter or digit. A plugin called anything else is installed under a converted
name (`My Plugin` becomes `my-plugin`). Two plugins with the same converted name, such
as `My Plugin` and `my-plugin` in two workspaces, share one ynh command: ynh keeps both
installed, but the `my-plugin` command runs the one installed last.

**Frontmatter round-trips:** every key in the JSONB blob (including custom/unknown keys)
appears verbatim in the SKILL.md YAML header. The spec can gain new keys without any
schema migration or assembly code changes.

**Packaged material travels with its skill (ADR-0085):** if you package a store with a
skill (`collective store bind -store <id> -skill <name>`), the store's files are written to
`skills/<name>/references/` at export time and its links collapse into a `links.md` there.
The total is size-capped, and a store whose backend can't be reached **fails the whole
download** rather than shipping a partial harness. A store bound to an agent does not travel
in the bundle. See the [Store spine tutorial](./store-spine.md) for how to bind and unbind.

---

## Step 6 — Check what you install

ynh does not check the bundle's signature or checksums. What fixes the content of an install
is the commit SHA you give it.

### Pin the commit

```bash
ynh install "https://<registry-host>/git/<collective>/<workspace-slug>/<plugin-id>" \
  --ref <full-commit-sha>
```

With the full 40-character SHA, ynh installs that commit or fails. A branch name such as
`main` installs whatever the bundle holds at that moment, and a short SHA is refused.

The web UI and the `collective` CLI do not show the SHA. Whoever reviews the bundle reads it
from git:

```bash
git ls-remote "https://<registry-host>/git/<collective>/<workspace-slug>/<plugin-id>" HEAD
# → <full-commit-sha>	HEAD
```

Get the SHA from that person by a route other than the registry. A SHA says which commit you
have, not who published it.

Limits of a pin:

- The registry serves only the current bundle. After any change to it, including a change
  of signing key, `--ref` with the old SHA fails. A pin detects change; it does not keep an
  old version available. A copy already installed stays as it is.
- `ynh update` leaves a pinned install on its commit. Once the bundle has changed, it warns
  that the commit was not found and updates nothing. To take the new bundle, install again
  with its SHA. An install made without `--ref` does move on `ynh update`.

### See what the bundle would run

```bash
ynh ls --format json        # shows each harness's id
ynh trust show <harness-id>
# → state: no-commands
```

`ynh trust show` lists every command a harness will run. A Collective bundle declares none,
so there is nothing to accept with `ynh trust accept`. A harness that does declare commands
does not run them until you accept them.

### Check the signature by hand

This shows that the files match what the registry signed. Run it on a clone:

```bash
git clone "https://<registry-host>/git/<collective>/<workspace-slug>/<plugin-id>" bundle
cd bundle

# The public key needs no login. The printf wraps it in the form openssl reads.
{ printf '\x30\x2a\x30\x05\x06\x03\x2b\x65\x70\x03\x21\x00'
  curl -s https://<registry-host>/git/.well-known/signing-key | base64 -d; } > ../signing-key.der
base64 -d < CHECKSUMS.sha256.sig > ../checksums.sig

# 1. The list of checksums is signed by that key.
openssl pkeyutl -verify -pubin -keyform DER -inkey ../signing-key.der \
  -rawin -in CHECKSUMS.sha256 -sigfile ../checksums.sig
# → Signature Verified Successfully

# 2. Every listed file matches its checksum (on Linux: sha256sum -c).
shasum -a 256 -c CHECKSUMS.sha256

# 3. No file has been added. Only the two checksum files should be printed.
comm -23 <(find . -type f -not -path './.git/*' | sed 's|^\./||' | sort) \
         <(sed 's/^[0-9a-f]*  //' CHECKSUMS.sha256 | sort)
# → CHECKSUMS.sha256
# → CHECKSUMS.sha256.sig
```

All three steps are needed. The key comes from the same server as the bundle, so this does
not show who published it.

---

## Verifying the API bundle's signature

Every response from `GET /v1/agents/{id}/bundle` includes an
`X-Collective-Signature` header (NFR12) when `COLLECTIVE_SIGNING_PRIVATE_KEY` is
configured. The header is a base64-encoded Ed25519 signature over the raw JSON
response body. Only a published agent has an API bundle:

```bash
collective publish <agent-id>

# CLI (recommended)
collective bundle verify <agent-id>
# → OK — bundle for agent <agent-id> verified against collective signing key
```

Or by hand:

The signature covers the response you were given, so sign in with your own token:

```bash
curl -s -D bundle.headers -o bundle.json -H "Authorization: Bearer $TOKEN" \
  "https://<registry-host>/v1/agents/<agent-id>/bundle"
grep -i '^x-collective-signature' bundle.headers | cut -d' ' -f2 | tr -d '\r' \
  | base64 -d > bundle.sig
{ printf '\x30\x2a\x30\x05\x06\x03\x2b\x65\x70\x03\x21\x00'
  curl -s https://<registry-host>/git/.well-known/signing-key | base64 -d; } > signing-key.der
openssl pkeyutl -verify -pubin -keyform DER -inkey signing-key.der \
  -rawin -in bundle.json -sigfile bundle.sig
# → Signature Verified Successfully
```

The `collective bundle verify` command wraps all three steps (fetch bundle,
fetch public key, verify signature) and exits non-zero if verification fails.

---

## Security properties

| Property | Mechanism |
|----------|-----------|
| Body encryption at rest | AES-256-GCM per workspace key, wrapped by `COLLECTIVE_ROOT_KEY` |
| Per-workspace isolation | Each workspace has its own 32-byte AES key; one workspace cannot read another's skills |
| Git auth | HTTP Basic — username + PAT; PAT stored as sha256 hash only; an `evals:run` token is refused |
| PAT expiry | `expires_at IS NULL OR expires_at > now()` enforced on every lookup |
| Bundle integrity | `ynh install --ref <full commit SHA>` installs that commit or fails. The Ed25519 signature over CHECKSUMS.sha256 is for checking by hand; ynh does not check it |

---

## CLI reference

```
collective plugin create       -name <n> [-description <d>] [-version <v>] [-workspace <slug>]
collective plugin list         [-workspace <slug>]
collective plugin skill create -plugin <id> -name <n> -body-file <path> [-frontmatter <json>]
collective plugin skill list   -plugin <id>
collective plugin skill attach -agent <id> -skill <id>
collective plugin skill detach -agent <id> -skill <id>
collective workspace token create -name <n> [-scope workspace:read|workspace:write|evals:run] [-expires <RFC3339>]
collective workspace token list   [-workspace <slug>]
collective workspace token revoke -id <id>
collective publish <agent-id>
collective bundle verify <agent-id>
```
