<!-- audience: user -->
# Tutorial: Share your availability and book time

By the end of this tutorial you will have opened up some weekly availability, and — from someone else's perspective — booked, confirmed, and cancelled time against it.

**Time:** about 15 minutes.
**Prerequisite:** you have another Partner to book with (in development, `kai` and `sam` both work).

---

## 1. Open the Schedule page

Click **Schedule** in the left-hand nav, then the **Weekly windows** tab.

![The Schedule page with the Weekly windows tab open, showing the weekly windows table and the add-window form](images/share-availability-and-book-time-weekly-windows.png)

This is where you tell Collective the *shape* of your bookable time — it doesn't take over your real calendar, it just describes when you're generally free.

---

## 2. Add a weekly window

Fill in:

- **Day** — the weekday this window applies to
- **Start** / **End** — the time range, in your own clock
- **Timezone** — start typing to search (it defaults to your browser's own timezone)

Click **Add window**. It appears in the table above the form.

![The weekly windows table with the newly added Monday window](images/share-availability-and-book-time-window-added.png)

If you're ever out for a specific date — a holiday, a conference — add a **dated exception** further down the page instead of removing the weekly window: mark it **Block** for time off, or **Open** for an extra one-off session.

![The Dated exceptions tab and its form](images/share-availability-and-book-time-exceptions.png)

---

## 3. Set your slot length

On the **Booking settings** tab, set **Slot duration** — how long a single bookable session is (30 minutes is a common choice). Whoever books your time picks from a grid of sessions this length; they can't request an arbitrary range.

![The Booking settings tab with Slot duration and Who confirms a hold](images/share-availability-and-book-time-booking-settings.png)

---

## 4. Someone books time with you

Switch to being the person booking (or ask a colleague to try this against your new availability). Open their profile — **Network → [find the person] → Book time**, or from their context page.

![A Partner's page with the Book time button](images/share-availability-and-book-time-profile.png)

![The booking page with open slots as buttons, the purpose filled in, the optional link to an existing collaboration and Request this time](images/share-availability-and-book-time-booking-page.png)

1. Pick a day, then pick one of the open slots — times are shown in your own timezone.
2. Write the **purpose** — what the time is for. This is required; it's the first thing the other person sees.
3. Optionally, attach an existing review, consultancy, or discussion by name.
4. Click **Request this time**.

This creates a **hold**, not a confirmed booking — the person you're booking still needs to say yes.

---

## 5. The hold lands in the inbox

Back as the person whose time was requested, the hold shows up on your **Dashboard**, alongside your questions and reviews. Open it to see the booking detail page: the time, the purpose, and **Confirm** / **Decline** buttons.

![The booked Partner's Dashboard with the new hold in the stream](images/share-availability-and-book-time-hold-on-dashboard.png)

![The booking page for a hold, with the purpose and the Confirm, Decline and Cancel buttons](images/share-availability-and-book-time-hold-detail.png)

Click **Confirm**. The requester is notified, and the booking is now confirmed.

![The booking page showing the confirmed status](images/share-availability-and-book-time-confirmed.png)

---

## 6. Cancel it

Either person can cancel a hold or a confirmed booking at any time, from the same booking detail page — click **Cancel**, then write a short reason. It's required: cancelling posts your reason to the booking's own Q&A thread, so the other person always sees why, not just that it happened.

![The Cancel section opened, with a reason typed above Confirm cancel](images/share-availability-and-book-time-cancel.png)

![The cancelled booking with the reason posted in its question thread](images/share-availability-and-book-time-cancelled.png)

---

## 7. Connect your calendar

Confirming every hold by hand is fine, but Collective can also check your *real* calendar and confirm automatically when it's clear. That needs a live connection — Collective augments your calendar, it never hosts it.

Go to **Spines → Credentials → Add a credential**, and choose a type:

- **iCal feed** — the simplest option for Google, Outlook, or a *publicly shared* iCloud calendar. Paste the calendar's **secret iCal URL**:
  - **Google Calendar**: *Settings → click your calendar under "Settings for my calendars" → Integrate calendar → Secret address in iCal format*.
  - **Outlook**: *Settings → Calendar → Shared calendars → Publish a calendar*, then copy the ICS link it gives you.
  - **iCloud (public calendars only)**: on [icloud.com/calendar](https://www.icloud.com/calendar/), click the calendar's name → turn on **Public Calendar** → copy the link, then change `webcal://` at the front to `https://`.
- **CalDAV** — the option for a **private** iCloud calendar (an iCal feed only reaches ones you've explicitly made public), and also covers Fastmail, Nextcloud, and self-hosted servers. You'll need:
  - **CalDAV URL** — for iCloud, `https://caldav.icloud.com/`.
  - **Username** — your Apple ID email.
  - **App-specific password** — not your Apple ID password. Generate one at [appleid.apple.com](https://appleid.apple.com/account/manage) → *Sign-In and Security → App-Specific Passwords*.

![The Add a credential form on the Spines page with iCal feed selected and the secret feed URL field](images/share-availability-and-book-time-ical.png)

Click **Add credential**, then **Validate** on its row — you'll see "We can see *N* events over the next 60 days." Collective only ever reads a count here; it never shows event details, and the URL/password you pasted is never shown again once saved.

![The credentials list after validating the calendar, showing the event count for the next 60 days](images/share-availability-and-book-time-ical-validate.png)

Both directions are read-only in v1: Collective checks your calendar for busy time, but never writes to it. Behind the scenes this is polled roughly every 15 minutes, not instantly — a change you make in your real calendar can take a few minutes to be reflected here.

---

## 8. Turn on auto-confirm

Back on the Schedule page's **Booking settings** tab, **Who confirms a hold** now offers **Auto** — it was disabled until step 7 connected a calendar (auto-confirm is a capability you earn by letting Collective see your whole calendar, not a default). Switch it on.

![Booking settings with Who confirms a hold set to Auto, available once a calendar is connected](images/share-availability-and-book-time-auto-confirm.png)

From now on, a new hold is checked against your calendar the moment it's decided: clear, and it confirms itself; conflicting, and it's declined automatically with a plain-language reason — you never get double-booked by a stale poll.

Disconnecting the calendar later (or a connection that stops responding) automatically switches you back to human confirmation — nothing is left silently running on data Collective can no longer see.

---

## 9. The three-notch dial: human, agent, or auto

**Who confirms a hold** is one dial with three notches, not a binary:

- **Human** (the default) — every hold lands in your inbox, exactly like steps 4–6 above.
- **Auto** (step 8) — earned by connecting a calendar; the system re-checks and decides for you.
- **Agent-mediated** — a middle ground: one of your own agents becomes your scheduling front desk. It can talk to whoever's requesting time on the hold's own page — answering questions, sharing prep material — and, only for the requesters you specifically trust it with, confirm on your behalf.

To turn it on:

1. Open the agent you want as your front desk (**Workspace → Agents → [agent]**) and click **Designate as scheduling front desk**. Only one agent can hold this at a time — designating a different one moves it.
   ![An agent's page with the Designate as scheduling front desk button](images/share-availability-and-book-time-front-desk.png)

2. Back on the Schedule page's **Booking settings** tab, switch **Who confirms a hold** to **Agent-mediated**. This option stays greyed out until step 1 is done — the platform won't let you point the dial at an agent that doesn't exist.
   ![Booking settings with Who confirms a hold set to Agent-mediated, available after designating a front desk](images/share-availability-and-book-time-agent-mediated.png)

3. On the **Agent policy** tab, the **Agent policy by requester** table is where you decide, person by person, how far your agent can go:
   - **Answer only** (the default for everyone, even with no row here) — your agent can talk on the hold's thread, but only you can click Confirm.
   - **Confirm within policy** — for requesters you name explicitly, your agent may also issue the confirm itself, but only when the slot re-check comes back clear (the identical check the human and auto paths use). A collision still waits for you.

![The Agent policy tab with one requester set to Confirm within policy and the Add a policy picker below](images/share-availability-and-book-time-agent-policy.png)

Whoever's on the other end of a hold always has an **Ask for a human** button on the booking page — clicking it is a one-way door: that specific hold stops being agent-decidable and needs your direct attention, no matter what policy you'd set for them. Anything your agent confirms on your behalf is shown as confirmed *by that agent*, never silently as you, in both the booking detail page and your notifications.

If you ever remove the front-desk designation from your agent (or withdraw the agent entirely), the dial fails closed: the next hold it would have touched reverts you to human confirmation automatically, the same way a dropped calendar connection reverts auto-confirm in step 7.

---

## 10. Get your bookings into your own calendar

Connecting your calendar (step 7) is one direction — Collective *reading* your real calendar. This step is the other direction: getting Collective's bookings *into* whatever calendar you actually use day to day. Both are read-only from Collective's side; neither writes anything back to the other.

**One meeting, right now** — open any booking's own page and click **Add to calendar**. It downloads a small `.ics` file for that single meeting; open it and your computer's calendar app will offer to add the event. This works for anyone involved in the booking, even someone who's never connected anything in step 7 — it's the zero-setup option. The same button is also on each row of the **Bookings** tab, so you don't have to open a booking just to export it.

![The Bookings tab listing bookings, each with an add to calendar button](images/share-availability-and-book-time-bookings.png)

**All your bookings, kept up to date** — on the Schedule page's **Bookings** tab, under **Calendar feed**, click **Enable calendar feed**. You'll get a one-time URL — copy it now, it's never shown again. This is a *subscribe* link: paste it into your calendar app once, and it keeps itself current from then on (your confirmed and cancelled bookings over a rolling 60 days), rather than a one-off download you'd have to keep re-doing.

![The Calendar feed section showing the one-time subscribe URL](images/share-availability-and-book-time-calendar-feed.png)

- **Google Calendar**: left sidebar → **Other calendars** → **+** → **From URL** → paste the link → **Add calendar**.
- **Apple Calendar (macOS)**: menu bar → **File → New Calendar Subscription…** → paste the link → **Subscribe**. You can set how often it auto-refreshes here.
- **Outlook**: **Add calendar → Subscribe from web** → paste the link.

If you ever click **Regenerate feed URL**, the old link stops working immediately — there's no overlap period. Any calendar app still subscribed to the old URL needs to be re-pointed at the new one.

---

## What's next?

- **Link a booking to ongoing work** → attach it to a review or consultancy thread next time, so the conversation and the time you booked live together
- **Understand the full engagement model** → [Agents & engagement levels](/concepts/agents-and-engagement-levels.md)
- **Bring a contact on board** → once they're a Partner, their rolodex card shows this same structured availability → [Contractor Network](/feature-reference/contractor-network.md)
