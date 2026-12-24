<!-- audience: user -->
# Grading a skill (the Medallion ladder)

Every skill you author starts **Ungraded**. This guide walks you through earning Bronze, Silver, and Gold from the skill editor — proof, at increasing levels of rigor, that your skill actually does what it says.

You'll need a skill already created (see [Publishing your first agent](/guides/publish-agent.md) if you haven't built one yet) and either your own LLM key or a collective key that covers eval spend — grading runs a real model, so each rung costs tokens.

---

## 🥉 Bronze — it loads, it works

From the skill's **Tests** tab, click **Run Bronze**.

![The skill editor Tests tab with the Ungraded chip and the Bronze smoke run section open, showing Run Bronze](images/skills-ide-bronze.png)

> 📷 **[Screenshot: the skill editor's Tests tab showing the Ungraded chip, the "Run Bronze" button, and a Bronze grade JSON smoke-run box (prompt + reply + cost line) after a pass]**

This runs your skill once, alone, on a neutral test persona, and shows you exactly what it did — the prompt it was given, the model's reply, and what it cost. A pass turns the chip **🥉 Bronze**. This is the fastest way to see your skill actually get used.

## 🥈 Silver — proven against a baseline

Silver needs an eval suite first — a handful of realistic prompts with the answer you'd expect. Use the **eval wizard** (or paste raw JSON) and, if you're stuck for cases, click **Suggest cases** to have the platform draft some from your skill's description.

![The Silver eval suite section with the eval case wizard and the Run Silver button](images/skills-ide-silver.png)

Click **Run Silver**. This runs each case twice — once with your skill loaded, once without — and grades on the pass-rate improvement against a floor (60% by default; your collective admin can raise it, never lower it). Because this dispatches multiple model calls per case, it runs as a background job: the button shows an estimate before you commit, and the page polls until the run finishes.

A pass turns the chip **🥈 Silver** — it outranks Bronze.

## 🥇 Gold — continuously proven

Gold is enrollment, not a single run: pick one or more models you want the skill watched against, from the **Gold** panel next to Tests and 🛡 Security. The platform re-runs your Silver suite on a schedule — for free when nothing's changed, spending only when the skill or its evals change — and puts an alert in your inbox if a watched model starts failing.

![The Gold continuous regression section saying Silver must be earned first](images/skills-ide-gold.png)

**🥇 Gold** only shows when *every* watched model is currently passing; a skill enrolled against three models that's quietly broken on one shows 🥈 Silver, not a false Gold badge, until you fix or drop the failing target.

---

## The security shield

Alongside the grade, every skill carries a separate 🛡 shield status (clean / flagged / inconclusive / unscanned) from an automatic capability scan. It's shown next to the grade, never folded into it — a skill can be Gold-graded and still be flagged, and you should treat a flag as something to look at before you rely on the skill.

![The Security shield section after a scan, reporting Clean with no findings](images/skills-ide-security.png)

---

## Going deeper

The feature-reference chapters cover the mechanics in full, including the CLI/API surface: [Bronze Smoke Run](/feature-reference/bronze-smoke-run.md), [Silver Grade](/feature-reference/silver-evals.md), [Gold Grade](/feature-reference/gold-continuous-regression.md), and [Runtime Skill Injection](/feature-reference/runtime-skill-injection.md) (how a graded skill runs in isolation). To share a graded skill with the rest of your collective, see [Browsing and installing skills from the marketplace](/guides/skill-marketplace.md).
