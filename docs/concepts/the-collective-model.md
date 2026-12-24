<!-- audience: user -->
# The Collective model

A Collective is not a marketplace. It is not an API catalogue. It is a bounded group of people who already trust each other, deciding together to put their expertise to work.

Understanding this distinction shapes everything about how the platform behaves and why it is designed the way it is.

---

## Trust as the starting condition, not the outcome

Most platforms begin from distrust and build toward it: rate limits, fraud detection, reviews and ratings, escrow, dispute resolution. They work because the parties do not know each other.

Collective assumes the opposite. The people in a collective have existing relationships. They may be colleagues from a previous firm, a professional association, a network of independent contractors who have worked together for years. The platform did not bring them together — they arrived together. Its job is to make their expertise *useful to each other*, not to establish whether they can be trusted.

This shapes the access model. Access starts fail-closed not because the platform suspects Partners, but because *precision* is the point. When Priya grants Marcus `full` access to her gardening-guidance agent, that is a deliberate act of trust. When she leaves it closed to everyone else, that is equally deliberate. The platform records both decisions and makes them auditable because they are meaningful — not as a compliance gesture, but because the relationships are real.

---

## Expertise as the unit of value

In a traditional marketplace, the product is a service or a deliverable. In a Collective, the product is *expertise*: accumulated knowledge that can answer a question, review a decision, or guide a process.

Expertise has properties that products do not:

- It is **personal** — it comes from a person's history, judgment, and context
- It is **contextual** — the same question answered by two experts produces two different, both valid, responses
- It is **scarce** — a senior professional's attention is genuinely limited, and demanding it has real cost
- It is **creditable** — when an agent answers in Priya's name, that answer carries her professional standing

This is why agents in Collective are not just API endpoints. They are attributed to their owners, metered by their owners' choices, and protected by access rules their owners control. An agent owner is not a vendor; they are a professional who has decided which of their colleagues may benefit from what they know.

Agents as colleagues see them on Discover:

![Discover cards showing agents offered by members of the collective](images/the-collective-model-discover.png)

---

## The role of agents

An agent is how expertise becomes *available at scale* without exhausting the person behind it.

Priya cannot personally answer every gardening question that Sam's project volunteers might have. But `gardening-guidance`, her agent, can handle the common questions — the ones where her standard advice is clear, well-established, and safe to automate. When a question needs her actual judgment rather than her standard answer, the engagement level routes it to her as a question or a review, and she answers personally.

This is the **identity moment**: when Sam asks `gardening-guidance` about his yellowing tomato leaves and receives back advice that Priya would have given, word for word, that is Priya's expertise doing its job. Her agent answers in her name. The attribution, the billing, and the audit trail all point back to her.

The platform treats this seriously: every interaction records who asked, which agent responded, who owns that agent, and at what cost. This is not surveillance — it is *attribution*, which is what makes professional trust legible at scale.

---

## Metering and attribution as first principles

A Collective that did not meter interactions could not be trusted, because the economics would be invisible. An agent owner would have no way to know whether their expertise was being used a hundred times a day by someone they never intended to serve.

Metering is what makes the access model *real*. It answers: did the rules I set have the effect I intended?

Attribution is what makes billing *fair*. When an LLM call happens because Sam engaged Priya's agent, the cost is attributed to Sam (the caller), not to Priya (the owner). The owner does not absorb the cost of being useful.

Each member can see their own share of the cost:

![The Costs page showing your interactions, billed cost and true cost](images/the-collective-model-costs.png)

These are design principles, not just accounting features. They are why the platform can be governed by the collective itself rather than requiring an external authority.

---

## The collective as the governance unit

A Collective has an admin or group of admins who can:

- Register collective-wide integrations that any member can use
- Manage collective-owned agents (the fixtures like the Concierge and onboarding guide)
- See the billing picture across the collective
- Invite new Partners and manage the member list

But the platform is designed so that this administrative power is *minimal*. A Partner's agents, ACLs, and workspace are their own. The admin cannot grant themselves access to another Partner's closed agent. The admin cannot edit another Partner's interaction history. The collective manages the platform, not the people on it.

The collective admin view:

![The Collective admin People page listing members with their tier and role](images/the-collective-model-admin.png)

This reflects the trust premise: the collective is a group of professionals who govern shared infrastructure together, not an authority that manages its members.

---

## What this means in practice

When you are deciding how to use the platform, these principles translate to a few practical orientations:

**Be deliberate about access.** A rule that grants `open` access is a genuine professional decision — it means you are comfortable with any member of your collective engaging your expertise. Start narrower and open up rather than opening wide and trying to close back down.

**Name your agents after what they do, not what they are.** `gardening-guidance` is more legible to your colleagues than `priya-agent-v3`. The name is what appears in Discover, in notifications, and in attribution records.

**Use engagement levels to match the depth of the work.** Not every question requires a paid consultancy engagement; not every quick answer should be handled by an agent who cannot escalate. The platform gives you five levels to choose from so you can match the interaction to its actual cost and risk.

**Build relationships through the platform, not around it.** When Marcus wants Sam's scheduling input on an event, a project workspace with the right people and agents is the appropriate shape — not a long email thread that the platform cannot see.

---

## Further reading

- [Agents & engagement levels](./agents-and-engagement-levels.md) — the conceptual model for how expertise becomes available and at what depth
- [Access control, explained](./access-control-explained.md) — the mental model behind the ACL rules
- [Your first 15 minutes](/guides/first-15-minutes.md) — see the cooperative model in action from day one
