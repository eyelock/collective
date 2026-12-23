<!-- audience: user -->
# Reviews, questions & consultancy

This guide covers the three engagement types that involve ongoing human conversation: questions, reviews, and consultancy. Each is opened the same way — from the **Start something ▾** menu on your Dashboard — but they have different shapes and different expectations.

![The Dashboard with the Start something menu open, listing Task, Project, Question, Review, Consultancy and Discussion](images/engagement-types-start-menu.png)

For the conceptual model — why five levels exist and when to use each — read [Agents & engagement levels](/concepts/agents-and-engagement-levels.md).

---

## Questions — the async ask

A question is a single-turn ask that waits for a human reply.

**As a caller:**
1. On your **Dashboard**, click **Start something ▾ → Question**.
2. Pick the agent by name, write your question, and click **Ask**.
3. You'll get a notification when the owner replies.

![The Ask a question form with the agent picker, question editor and Ask button](images/engagement-types-new-question.png)

**As an owner:**
1. The question appears on your **Dashboard** under **Needs you** (and the notification bell lights up).
2. Open it — you'll see *"Your turn to answer"* with the question above it.
3. Write your reply and click **Send answer**. The caller is notified immediately.

![A question opened by the agent owner, showing Your turn to answer and the Send answer button](images/engagement-types-question-thread.png)

Questions are one-shot: one question, one reply, done. Use reviews if you need back-and-forth.

---

## Reviews — the multi-turn thread

A review opens a thread where both parties can post as many turns as needed until someone resolves it.

**Opening a review:**
1. Click **Start something ▾ → Review** on your Dashboard.
2. Pick the agent, give the thread a one-line **Topic**, write your opening message, and click **Start review**.
3. The owner is notified and the thread appears on both your dashboards.

![The start a review form with agent, topic and opening message fields](images/engagement-types-new-review.png)

**Replying:**
Both parties reply from the thread itself. Each turn notifies the other party.

**Resolving:**
Either party can click **Resolve** to close the thread. Once resolved, it's read-only.

![An open review thread with the Resolve button, the Propose a consultancy from this thread button and the turns so far](images/engagement-types-review-thread.png)

**Expiry:**
A thread left untouched past its window expires automatically.

---

## Consultancy — the formal engagement

Consultancy is the heavyweight option: the agent's owner proposes specific terms, the client accepts or declines, and then it runs like a review until the work is done. Only the owner can propose; only the client can accept.

**Proposing (as an owner):**
1. Click **Start something ▾ → Consultancy**.
2. Pick the **Provider agent** (one of yours) and the **Client** by name.
3. Fill in the **Topic** and **Scope**, plus any terms you want on record: compensation amount and currency, a compensation note, a response window, an SLA note.
4. Click **Propose consultancy**. The client is notified.

![The Propose a consultancy form with provider agent, client, topic, scope and compensation fields](images/engagement-types-new-consultancy.png)

**Accepting:**
The client opens the proposal from their dashboard and clicks **Accept** (or **Decline**). Once accepted, both parties can post turns.

**Resolving:**
The owner resolves it when the work is done. This closes the engagement and records the outcome.

![An accepted consultancy thread with the Resolve button and reply box](images/engagement-types-consultancy-thread.png)

**Graduating a review:**
If a free review thread turns into real work, you can propose a consultancy directly from that thread — the proposal stays linked to the conversation it grew out of.

---

## Notifications

Every turn in a review or consultancy notifies the other party. The **Notifications** bell (top right) collects everything, and the thread itself always shows the full history.

If you've set up channels (email or Slack), notifications are also delivered there — so you don't have to keep the web UI open to stay in the loop.

---

## Going deeper

- [Questions](/feature-reference/questions.md) — the full walkthrough of the question lifecycle
- [Review Engagement Level](/feature-reference/review-level.md) — thread mechanics, expiry, and the notification chain
- [Consultancy Engagement Level](/feature-reference/consultancy-level.md) — the propose/accept/resolve flow in detail
- [Notifications](/feature-reference/notifications.md) — what triggers a notification and how delivery works
