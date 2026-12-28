<!-- audience: operator -->
# How to run agents and evals on a local model

This guide takes a fresh checkout to an agent that answers and a Silver eval that is judged. A model on your own machine does all the model work, and you need no vendor key.

> **Watch out: small local models make weak judges.** The judge of a Silver eval is the same local model. It can pass a wrong answer or fail a good one. Read the answers on the scorecard before you trust a grade.

## Before you start

- The prerequisites of the [Dev Setup](/runbooks/dev/dev-setup.md), with `make install` done once in your checkout.
- [Ollama](https://ollama.com), running. This guide uses it as the model server. The gateway needs a server with an OpenAI-compatible API.
- About 2 GB of free disk for the model `qwen2.5:3b`.

## 1. Get the model

```bash
ollama pull qwen2.5:3b
curl -s http://localhost:11434/v1/models
```

The list that `curl` prints includes `qwen2.5:3b`.

## 2. Start Collective against your model server

In the terminal that will run the stack:

```bash
export OPENAI_API_BASE=http://localhost:11434/v1
export OPENAI_API_KEY=local
unset ANTHROPIC_API_KEY
make dev
```

`OPENAI_API_KEY` is a placeholder, not a vendor key. Ollama ignores it, and the Concierge does not use its OpenAI vendor while the value is empty.

Wait until every process but `seed` shows `UP`.

`OPENAI_API_BASE` replaces OpenAI for the whole installation. See [Multi-Vendor LLM and Partner BYOK](/feature-reference/multi-vendor-byok.md) for what that changes.

## 3. Make the model the collective default

1. Open <http://localhost:7500> and sign in as `kai` with the password `dev`.
2. In the sidebar, under **Collective admin**, click **Agents**, then open the **Models** tab.
3. Under **Add a model**, enter these values, leave all four rates empty, and click **Add model**:

   | Field | Value |
   |---|---|
   | Vendor | OpenAI |
   | Model id | `qwen2.5:3b` |
   | Display name | `Local Qwen` |
   | Context window | `32768` |
   | Supports tools | ticked |

4. Under **Collective default**, choose **Local Qwen** and click **Save default**.

Agents and skill evals that have no model of their own now run on your model, unless the agent's owner has set a personal default.

The database keeps this setting between runs of `make dev`. To undo it, set **Collective default** back to **Platform default**.

## 4. Ask an agent

In a second terminal, in the same checkout:

```bash
make build-cli
export REALM=c0
./bin/collective login --user kai
./bin/collective workspace agent create -name local-helper \
  -prompt "You are a helpful assistant. Answer in one short sentence."
```

`REALM=c0` points the CLI at the dev stack's sign-in realm. Without it, `login` answers `Realm does not exist`.

The last command prints the new agent. Copy its `agent_id`, then ask it:

```bash
./bin/collective interact <agent-id> -payload '{"text":"What colour is a clear daytime sky?"}'
```

The result holds the model's reply under `answer`. The first reply is the slowest, because the server loads the model.

## 5. Run and judge a Silver eval

1. In the web UI, click **Skills**, then **New skill**.
2. Enter the name `release-note` and the description `Use when asked to write a release note for a change.`
3. Click **Next** until you reach **Body**, and enter: `Write a release note as one line that starts with the word Shipped: and a colon.`
4. Click **Next**, then **Create skill**.
5. Open the skill, then its **Tests** tab. Under **Silver eval suite**, click **JSON**, replace the text with this suite, and click **Save evals**:

   ```json
   {
     "skill_name": "release-note",
     "evals": [
       {
         "id": 1,
         "prompt": "Write a release note for the new search box.",
         "expected_output": "One line that starts with 'Shipped:' and names the search box.",
         "assertions": ["The reply is a single line about the search box that starts with 'Shipped:'"],
         "checks": [{ "type": "contains", "claim": "Shipped:" }]
       }
     ]
   }
   ```

6. Reload the page, then click **Run Silver**.

The result you want from this step is a judged scorecard: the pass rate with the skill and without it, and the judge's evidence for each case. It is not certain that the skill earns Silver. The same small model writes the answers, judges them, and decides the **Trigger score** that Silver also needs. With `qwen2.5:3b`, expect **Not Silver yet**, and expect the numbers to change from one run to the next.

To see the usage, click your avatar, then **Costs**. It reads **no price set**, because the model has no rates.

## Time limits for a slow model

| What waits | Limit | If your model is slower |
|---|---|---|
| One agent run, or one model call in an eval | 2 minutes | Use a smaller model. There is no setting for this limit. |
| A whole Silver run | 10 minutes | Use fewer cases, or a smaller model. |
| An MCP client without task support | 60 seconds by default in the MCP SDK | Raise the request timeout on the client. |

## Going deeper

- [Silver Grade: the eval loop](/feature-reference/silver-evals.md): how a run works and how the grade is decided.
- [Multi-Vendor LLM and Partner BYOK](/feature-reference/multi-vendor-byok.md): vendors, keys and your own model server.
- [Billing reports](/feature-reference/billing-reports.md): how usage with no price is counted.
