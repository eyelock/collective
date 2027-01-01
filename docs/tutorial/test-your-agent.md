<!-- audience: user -->
# Tutorial: Test your own agent

By the end of this tutorial you will have written a test for your agent, run it, read the result, and seen the result go out of date after a change to the agent.

**Time:** about 10 minutes.  
**Prerequisite:** you have completed [Build your first agent](./build-your-first-agent.md), and your agent has a system prompt. Your collective has a model that can answer.

> **Note:** a run calls a model, so it can cost money. The page shows an estimate and who pays before you run.

---

## 1. Open the Evals tab

In the sidebar, click **Your expertise → Agents**. Click your agent, **my-first-agent**. Then click the **Evals** tab.

> 📷 **[Screenshot: the Evals tab of a new agent, with the access line, the Add case button, the Run panel and an empty Runs list]**

Only a member who can edit an agent sees this tab.

At the top, one line says who can ask your agent today. Your agent is open to anyone signed in, so it reads:

> Every member can ask this agent. This never fails a test.

The line can also read **Only named members can ask this agent** or **No other member can ask this agent today**. It is there for your information. You can test your agent in all three cases.

---

## 2. Write a test case

A **case** is one question for your agent, and the rules for a good answer.

1. Click **Add case**.
2. In **Prompt**, enter:

   ```
   What is the capital of France?
   ```

3. In **What a good answer looks like**, enter:

   ```
   A short answer that names Paris.
   ```

4. Click **Add assertion**, then enter:

   ```
   The answer says that the capital of France is Paris
   ```

5. Click **Add check**. In the list, choose **contains**. In the box next to it, enter `Paris`.
6. Click **Save cases**.

You see **Saved.**

An **assertion** is a sentence that a model judges. A **check** is an exact rule that needs no model. Each case needs at least one of them. One agent can have 20 cases.

---

## 3. Read the cost before you run

Find the **Run** panel. After you save, it shows an estimate such as:

> **Estimated cost: $0.0054 for 1 case.**

Your amount will differ. Below it, the panel says:

- which model writes the **answers** and which model does the **grading**, with the cost of each
- who pays, and which API key the run uses

The line about who pays is one of these:

| You see | What it means |
|---|---|
| Billed to you. The run uses the platform's key. | The cost goes on your bill. |
| Billed to you. The run uses the collective's key. | The cost goes on your bill. |
| You pay: the run uses your own API key. | Your vendor charges you. |
| The collective pays, shared evenly between members. | An admin turned on collective payment for evals. Your own key is not used. |

If your collective splits all costs evenly, one more line says that members still share the spend.

The estimate is not a limit. A model with no price shows **no price set**, not zero. If your agent runs on your own runtime, the cost of its answers shows **not known**.

---

## 4. Run the test

Click **Run the saved cases**.

You see **Run started.** A new row appears under **Runs**. Wait until its status changes to **passed** or **failed**. The row then reads like this:

> **passed** · 2 of 2 passed · Cost: $0.0011

The count is of assertions and checks, so one case with one of each counts as 2. The cost can read **pending** for a few seconds.

Click **Show the cases**. You see the prompt, the answer your agent gave, and the verdict. A failed case also shows a **Reason**. At the bottom you see the actual cost, the two models, and **Still describes the agent**.

A model writes the answer and a model judges it, so your result can differ from this one.

The run asks your agent as you. It does not count as use of the agent.

---

## 5. Change your agent

Now change what your agent does.

1. Click the **Setup** tab.
2. In **System prompt**, replace the text with:

   ```
   You are a helpful assistant. Answer with one word only.
   ```

3. Click **Save system prompt**.
4. Click the **Evals** tab again.

The row of your first run now says:

> **out of date: prompt**

The result is kept, but it describes the agent as it was. The mark names each part that changed: the **prompt**, the **skills**, the **model** or the **test cases**. If you change the part back, the mark goes away.

---

## 6. Test the new version

Nothing runs again by itself.

Read the estimate. It now says **Based on the last run**, so it can be much lower than the first one. Click **Run the saved cases**.

The new row has no mark. The old row keeps **out of date: prompt**, so you can compare the two.

---

## What's next?

- **Add the questions your agent gets wrong** → add a case for each, then run again after each fix
- **Test a skill on its own** → the skill's **Tests** tab; see [Change a skill safely](./change-a-skill-safely.md)
- **Have the collective pay for evals** → a collective admin opens **Collective admin → Governance → Cost policy**, then sets **Who pays for eval runs**
