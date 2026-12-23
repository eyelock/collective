# 0092 — The Integrations tab is ONE shared surface

- Status: Accepted
- Implementation: Implemented — `integrations_tab` template renders the entire tab (list panel + add panel) for BOTH Workspace settings and the Collective admin console; the calling pages pass only scope copy
- Date: 2026-06-06
- Builds on: ADR-0086 (unified instances), ADR-0091 (admin-only collective binding)

## Context

The workspace and admin integrations screens must be identical. Unifying one
piece at a time (the table, the Test button, the add form, the webhook slabs)
left the screens diverging, because the parity boundary was drawn around the
*table widget*: panel headings, intro paragraphs, footnotes, and a stray
costs note were handwritten twice, once per page. A zone written twice drifts
— structurally, regardless of care.

The product statement: **the whole tab is the
surface — the list of instances and the form that adds them are equal halves
of it.** A user moving between workspace and admin must recognise the page
instantly; the only legitimate differences are the ownership words and
genuinely scope-specific capability.

## Decision

One template, `integrations_tab` (base.html), renders the **entire tab
body** — list panel (heading, intro, table, footnote) and add panel (heading,
help, form) — for both pages. The calling page passes a dict and nothing
else; structure changes happen in the shared template or nowhere.

Allowed to differ, exhaustively:

1. **Scope copy** — Title / Intro / Footnote / AddHelp strings
   ("your ↔ collective"), endpoint bases, the empty-state line.
2. **Inbound setup rows** — rendered only where inbound exists, which today
   is collective scope only (there is no personal inbound yet). When personal
   inbound ships, the identical rows appear on the workspace page from the
   same template, data-driven — no page change.

Anything not on this list that differs between the two pages is a bug.

Also fixed under this contract:

- The admin console's costs note rendered **outside the tab panels** — on
  every tab, including Integrations. Folded into the Cost policy panel help.
- Row actions (Test / Remove) wrapped to two ragged lines — Pico's full-width
  form buttons. `td.col-row-actions` puts them on one right-aligned line,
  equal width; the test verdict drops to its own line below.

## Consequences

- Drift in this surface is now structurally impossible: there is one body.
- Review standard for "same screens" claims generally: the acceptance test is
  **side-by-side screenshots**, not shared-component diffs — silhouettes, not
  data.
- Other "same screen at two scopes" surfaces (e.g. future store/skill admin
  views) should follow this shape: whole-surface partial + scope-word dict,
  with the allowed-to-differ list written in the template's header comment.
