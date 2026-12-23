---
name: Walk Finding
about: Something found while live-driving a partner journey (dogfood / acceptance walk)
title: "[Walk]: "
labels: walk-finding
assignees: ''
---

## The moment

Where in the journey it happened, as the partner experienced it
(e.g. "fresh partner, first login, clicked Ask the Concierge").

- **Walking as**: <!-- partner username + how fresh (first login? established?) -->
- **Journey step**: <!-- discover → ask → handoff → review → graduate → … -->

## What the partner saw

Screenshot + one sentence. What made it confusing, a dead end, or wrong?

## What should have happened

The behaviour that would have kept the journey moving.

## Severity (the walk scale)

- [ ] P0 — the journey cannot continue / the exit signal doesn't land
- [ ] P1 — continues, but a partner would bounce or lose trust
- [ ] Nit — polish; batch with the next walk-fixes PR

## Standing-rules check

- [ ] UUID shown/asked
- [ ] Single-line description field
- [ ] Agent overpromised an action it can't take
- [ ] Owner/asker perspective leak (copy written for the other party)
