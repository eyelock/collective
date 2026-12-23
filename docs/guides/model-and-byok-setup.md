<!-- audience: user -->
# Choosing a model and bringing your own key

Every LLM call in Collective runs under a vendor + model, and against a key — yours, your collective's, or the platform's. This guide covers setting your own default and, if you want to pay a vendor directly instead of routing through the platform's key, adding your own.

---

## Setting your own default model

Open **Workspace settings → Models**. Pick a vendor and model from the enabled catalogue — this becomes the default for agents you own that don't have their own pin. The same page shows the rate card for both vendors, so you can see what a given model costs before you commit to it.

![Workspace settings, Models tab: the model rate card, the default model picker and the bring your own key fields](images/model-and-byok-setup-settings-models.png)

## Adding your own key (BYOK)

On the same page, add an API key for a vendor (Anthropic or OpenAI) in the **API key** field. The field is write-only — once saved you can't read the key back, only replace it or clear it. Saving **validates the key immediately**: you'll see verified or rejected inline, and you can re-check it any time with **Test key**.

Once you have a valid key for a vendor, your calls to models on that vendor run against your own key, not the collective's — you're billed by the vendor directly, and Collective's cost ledger records the true cost against your key rather than a shared one.

If you set a default model on a vendor you don't hold a key for, the page warns you: those calls fall back to the collective's key (or fail honestly, never silently, if there isn't one either).

## Setting the collective default

Collective admins set the fallback every member gets if they haven't configured their own, from **Admin console → Models**, the same picker over the same enabled catalogue.

![The Collective default card with the default model picker](images/model-and-byok-setup-admin-default.png)

![The admin Models tab with the catalogue and rates and the Retire actions](images/model-and-byok-setup-admin-models.png)

## Pinning a model to one agent

An agent can override both defaults with its own pin, set in **Agent builder, step 3** or from **agent detail → Setup → Model**.

![The Model card on an agent Setup tab with the Preferred model picker](images/model-and-byok-setup-agent-model.png)

---

## Going deeper

The [True-Cost Distribution](/feature-reference/true-cost-distribution.md) and [Multi-Vendor BYOK](/feature-reference/multi-vendor-byok.md) feature-reference chapters cover the resolution order (agent pin → your default → collective default → platform default) and the API surface in full, including how true cost is attributed back to whichever key actually served the call.
