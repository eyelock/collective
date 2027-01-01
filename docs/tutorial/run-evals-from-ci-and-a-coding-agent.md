<!-- audience: user -->
# Tutorial: Run evals from a CI job and from a coding agent

By the end of this tutorial a CI job will have tested one of your skills and failed, a coding agent will have fixed the skill's draft, and the same job will pass.

**Time:** about 20 minutes.  
**Prerequisites:**

- a Collective that you run yourself, with a model that can answer
- you have completed [Your first session](./your-first-session.md) and are logged in
- a terminal, [git](https://git-scm.com), Go 1.26 or later, Node 24 or later and [pnpm](https://pnpm.io)
- for the second half, [Claude Code](https://claude.com/claude-code) on the machine that can reach your Collective

> **Note:** every run calls a model, so it can cost money. This tutorial starts four or so runs of one test case.

> **Watch out:** the coding agent half works only with a Collective that you run yourself. A coding agent cannot connect to a hosted Collective yet.

---

## 1. Create a skill

In the sidebar, click **Your expertise → Skills**, then **New skill**.

The wizard has four steps. Fill in these values and leave everything else as it is:

```
Name:        sign-off
Description: How to greet a person. Use when someone says hello.
Body:        Greet the person warmly.
```

Click **Next →** to move between steps, then **Create skill** on the last one.

In the list of skills, click **sign-off**. Look at the address bar. The long code between `skills/` and `/edit` is the skill's **id**. Keep it for later.

---

## 2. Write the test

Open the **Tests** tab, then **Silver eval suite**.

1. In **What should this skill help with?**, enter `Say hello to me.`
2. Click **+ Add check**. In the list, choose **contains**. In the box next to it, enter `Have a good day`.
3. Click **Save evals**.

The skill says nothing about wishing anyone a good day, so this test should fail. That is the point.

---

## 3. Make a token for the CI job

A CI job signs in with a token that can only run evals and read their results.

1. Click your name at the top right, then **Profile**.
2. Open the **API tokens** tab.
3. In **Name**, enter `ci`.
4. In **Scope**, choose **evals:run (run evals only)**.
5. In **Expires at**, pick a date about a month from now. It is required, and it can be at most 90 days ahead.
6. Click **Create token**.

The token starts with `cpt_`. It is shown once, so copy it now. A CI system keeps it as a secret.

> **Danger:** anyone who steals this token can start runs until it ends or you revoke it, and spend the payer's money. They can also read what a run stores: the answers and a copy of the agent's prompt. A maximum cost does not stop this, because whoever starts the run states it. There is no spending cap.

---

## 4. Run the CI job

A CI job is a few shell commands on a machine with no one watching. Run the same commands in your own terminal.

Get Collective's source and build the `collective` command:

```bash
git clone https://github.com/eyelock/collective
cd collective/clients/cli
go build -o collective .
```

Give the job what it needs. Use your own gateway's address; on a local install it is `http://localhost:7100`. The second line waits for you to paste the token and press Enter, and shows nothing.

```bash
export GATEWAY_URL=http://localhost:7100
read -rs COLLECTIVE_TOKEN && export COLLECTIVE_TOKEN
export SKILL_ID=<the id from step 1>
```

Now the job itself:

```bash
./collective eval run -skill "$SKILL_ID" -max-cost 0.10
```

It prints the estimate and who pays, starts the run, waits, and reports. Yours reads like this:

```
Estimate: $0.020968 (cases: 1)
Answers: anthropic/claude-haiku-4-5 (key: platform)
Grading: anthropic/claude-haiku-4-5 (key: platform)
Billed to: you
Run 4de47e4a-747c-4c4e-87de-63b9cf1e50d3 started
Run 4de47e4a-747c-4c4e-87de-63b9cf1e50d3: failed
  case 1 failed: check failed: contains Have a good day (output does not contain "Have a good day")
Started with the token ci
Actual cost: $0.00014
error: the run failed
```

Your models and amounts will differ. Type `echo $?` and you see `3`: the run finished and failed, so a CI system marks the job as failed.

| Exit code | Meaning |
|---|---|
| `0` | The run passed |
| `1` | It could not run or finish: refused, ended in an error, no connection, or the wait timed out |
| `2` | The command was typed wrong |
| `3` | The run finished and failed |

`-max-cost` is required with this token. If the estimate is higher, or is not known, nothing starts.

> **Watch out:** the maximum is compared with the estimate only. It is not a spending limit. A run that costs more than its estimate is not stopped.

In your own CI system, put those commands in a job, store the token as a secret named `COLLECTIVE_TOKEN`, and set `GATEWAY_URL` to an address the runner can reach.

---

## 5. Connect the coding agent

The agent signs in as you, not with the `cpt_` token. That token does not work here.

In the same terminal, go back to the top of the source, install the adapter that gives an agent Collective's tools, and log in:

```bash
cd ../..
make collective-mcp-deps
unset COLLECTIVE_TOKEN
clients/cli/collective login -user <your username> -password <your password>
```

> **Watch out:** `unset COLLECTIVE_TOKEN` matters. While the variable is set, the adapter uses it instead of your login, and every call is refused.

Tell Claude Code about the adapter. The two paths must be absolute, so the command builds them from where you are. `CONCIERGE_URL` is your Concierge's address; on a local install it is `http://localhost:7200`.

```bash
REPO=$(pwd)
mkdir -p ~/collective-agent && cd ~/collective-agent
claude mcp add --scope project collective --env CONCIERGE_URL=http://localhost:7200 \
  -- "$REPO/adapters/mcp-stdio/node_modules/.bin/tsx" "$REPO/adapters/mcp-stdio/src/index.ts"
```

---

## 6. Let the agent fix the skill

Start Claude Code in that folder with `claude`. Approve the `collective` server when it asks. Then send this, with your skill's id:

```
Run the evals of the Collective skill <id>. If a case fails, read why,
save a better draft, and run again. Tell me what each run cost.
```

Claude Code asks before it uses a tool. Allow each one. You see it:

1. ask for the estimate, then confirm and start a run
2. read why the case failed
3. read the skill's draft and save a better one
4. run again, and report that the case passes

Your agent words its answer and its new draft in its own way.

The agent confirms the paid runs itself. In Collective's own chat, a person confirms them on a card.

> **Note:** your login lasts a short time, 30 minutes on a local install. When calls start to be refused, run `collective login` again and restart Claude Code.

No tool makes a draft live, and no tool changes a test. Open the skill in the web UI: it says **Unpublished changes**. Your agents still use the old text until you click **Make live**.

---

## 7. Run the CI job again

Go back to the folder with the `collective` command and run the job's commands again. Give the token again, as you removed it in step 5:

```bash
cd "$REPO/clients/cli"
read -rs COLLECTIVE_TOKEN && export COLLECTIVE_TOKEN
./collective eval run -skill "$SKILL_ID" -max-cost 0.10
```

The run now ends with **passed**, and `echo $?` shows `0`.

A skill run tests the **draft**, so the job passes before you make the draft live.

---

## 8. Revoke the token

When a job no longer needs its token, or someone else may have seen it:

1. Click your name, then **Profile**, then **API tokens**.
2. On the `ci` row, click **Revoke** and confirm.

The token stops at its next request. Run the job again and it is refused, with exit code `1`.

If you do nothing, the token stops on its end date.

---

## What's next?

- **Make the fix live** → [Change a skill safely](./change-a-skill-safely.md)
- **Test an agent instead of a skill** → `-agent <id>` in place of `-skill <id>`; see [Test your own agent](./test-your-agent.md)
- **Look up the agent's tools** → [MCP tools reference](/protocol/mcp-tools.md#eval-tools-adr-0198)
