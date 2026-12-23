---
name: collective-ux
description: The Collective web UI's UX framework and component patterns — currently Basecoat UI (ADR-0124), build-free, server-rendered Go html/template + HTMX. Documents exactly how each Basecoat component (table, card, form, button, badge, alert, tabs, dropdown-menu, toast) is used in this codebase, plus the col-* layer conventions layered on top, so components get built the same way every time instead of guessed or re-derived per screen. Load this before writing or reviewing ANY markup in services/web/templates, or before styling anything in services/web/static/collective.css.
metadata:
  last-verified: "2026-07-08"
  framework: "basecoat-ui"
  adr: "0124"
---

# Collective — UX framework primer

The UX framework of choice is **Basecoat UI** (basecoatui.com), per ADR-0124
(`docs/architecture/adr/0124-adopt-basecoat-ui-component-look.md`). This skill
is the framework-agnostic entry point — if the framework ever changes, replace
this file's content, not its name or the habit of loading it first.

## The constraint that shapes everything

`services/web` is server-rendered Go `html/template` + HTMX. **There is no
frontend build pipeline** — no npm, no Tailwind runtime, no bundler. Basecoat
was chosen specifically because `basecoat.cdn.min.css` is pre-compiled (zero
`@tailwind` directives) and its ~19 kB JS auto-initialises components via a
`MutationObserver`, so HTMX swaps just work with no manual re-init. Never
suggest adding a build step, a component framework (React/Vue/Alpine), or
hand-rolled CSS that duplicates what Basecoat already provides.

Vendored, build-free, loaded unconditionally in `base.html` (so on every page, whether or not that page uses every component):
- `static/vendor/basecoat/basecoat.cdn.min.css`
- `static/vendor/basecoat/basecoat-all.min.js`
- `static/vendor/basecoat/basecoat-combobox.cdn.min.css` + `.min.js`

Only the actual `<div class="combobox">` *markup* is opt-in per page (e.g. `admin.html`, `workspace.html`, `skill_editor.html`, `partials/integrations.html`) — the assets themselves are always present.

### Version drift: don't trust basecoatui.com's current docs for class names

The vendored CSS/JS is pinned to an **older Basecoat release** than what's live on basecoatui.com today. The current upstream docs describe a `data-variant="secondary"` / `data-size="lg"` attribute API (e.g. `<button class="btn" data-variant="destructive">`). **This is not a stylistic alternative — it does not render at all in this app.** Checked directly against `static/vendor/basecoat/basecoat.cdn.min.css`: the only `[data-variant=...]`/`[data-size=...]` attribute selectors it defines are scoped to `.sidebar nav>section` items (a sidebar-nav sub-component this codebase doesn't use) — there is no `[data-variant=destructive]` rule for `.btn`, `.badge`, `.alert`, or anything else. Writing `data-variant="destructive"` on a button today produces a silently unstyled default button, not an error — easy to miss in review. What actually renders correctly is the compound-class form: `.btn-destructive`, `.btn-lg-icon-outline`, `.badge-destructive`, `.alert-destructive`, etc.

**Always use the class names this file documents (grounded in the vendored CSS and the templates). Never write the `data-variant`/`data-size` attribute syntax shown on the live basecoatui.com site — it is a future-upgrade target, not something usable against the currently vendored assets.** A snapshot of the live docs is kept at `references/basecoat-upstream.md` purely as upgrade-planning context.

All Collective-specific styling lives in **one file**: `services/web/static/collective.css`. Read it before adding new CSS — the pattern you need almost certainly already exists there, documented with a comment explaining why.

## The two layers: pure Basecoat vs. `col-*`

Two things are true at once and mixing them up is the most common mistake:

1. **Most components are pure Basecoat** — literal classes straight from basecoatui.com/components/*, no shim. Tables, forms, buttons, badges, alerts, tabs, dropdown-menus, toasts are all this way as of the ADR-0124 pass.
2. **`col-*` is Collective's own layout/semantic layer**, kept from the pre-Basecoat (Pico) design and reskinned via a token-alias block rather than rewritten. It exists for things Basecoat doesn't have an opinion on: page headers, the home/context activity stream, role pills, panels, tab-as-link-with-`is-active` filter bars, etc. **Never invent a new `col-*` class if a pure-Basecoat pattern already covers the need** — check this file and `collective.css` first.

When in doubt: if basecoatui.com/components has it, use the literal Basecoat class. Reach for `col-*` only for Collective-specific layout that has no Basecoat equivalent, and reuse an existing `col-*` class before adding a new one.

## Component-by-component: how we actually build these

### Page header
Every top-level page header (the one with the page's `<h1>`) is a plain `<hgroup>` — title plus, optionally, a one-line intro directly inside it. Nothing else goes in this element, ever:
```html
<hgroup>
  <h1>Skills <span class="badge-secondary col-count">{{len .Skills}}</span></h1>
  <p>Your workspace skill library — reusable prompts you can attach to any agent.</p>
</hgroup>
```
**The one-line intro/subhead MUST live INSIDE the `<hgroup>` — never as a sibling `<p>` placed after it closes.** Checked directly against `collective.css`: the page's vertical accent bar (`border-left: 3px solid var(--primary)`, the "vertical highlight" from the original mockup) is keyed off `hgroup:has(h1)` — it covers only what's physically nested inside that element. An intro paragraph placed outside renders as plain untinted text sitting below the header instead of reading as part of the same highlighted block. A dynamic per-entity subhead (status pill, breadcrumb, owner) on a detail page follows the same rule — it goes inside the `<hgroup>` too (see `agent_detail.html`, `workspace.html`), it's just not literal prose.

**A `.col-page-actions` cluster (search box, "+ New X" button, "Start something ▾") is NEVER nested inside the `<hgroup>` — it always renders as its own sibling block immediately after it, untinted:**
```html
<hgroup>
  <h1>Skills <span class="badge-secondary col-count">{{len .Skills}}</span></h1>
  <p>Your workspace skill library — reusable prompts you can attach to any agent.</p>
</hgroup>
<div class="col-page-actions">
  <input type="search" class="input col-list-search" data-list-search="#skills-table" placeholder="Search skills…" aria-label="Search skills">
  <a href="..." role="button" class="btn-sm-outline">Browse marketplace</a>
  <a href="..." role="button" class="btn-sm">{{icon "plus"}} New skill</a>
</div>
```
Putting `.col-page-actions` inside the same wrapper as the `<h1>` paints the search box and buttons inside the tinted accent-bar zone — visually implying they're part of the page's identity chrome, when they're really page-body controls (a search/filter is scoped to the list below it, not the page title). `.col-page-header` (the old two-column-flex div wrapping title+actions side by side) is retired — every page now uses bare `<hgroup>` for its header, full stop; don't reach for `.col-page-header` in new code.

**Never nest a second `<hgroup>` or any header-like wrapper inside another one.** `hgroup:has(h1)` matches on any descendant `<h1>`, so a nested `<hgroup>` wrapping the same `<h1>` a second time paints two vertical bars at different offsets instead of one. If a page needs a grouping div for unrelated reasons (e.g. a back-link line above the title), use a plain classless `<div>` — it doesn't match the selector.

This rule is specific to the **top-level page `<h1>` header**. Subsection headers further down a page (a `<h2>`/`<h3>` list header like "Members" inside `admin.html`/`workspace.html`, or "Discussions" inside `forum_detail.html`) are a different, unrelated pattern — `hgroup:has(h1)` never matches them, they're never tinted, and they can keep pairing a heading with `.col-page-actions` side by side (that layout genuinely works there; it's only wrong for the page's own identity header).

### Vertical rhythm between stacked page-header blocks

A top-level page's header stack — `<hgroup>`/`.col-page-header` → `.tabs` (if any) → `.col-page-actions` (if any) → the page's main `.card` — uses **one consistent step, `1rem`, between every adjacent pair, regardless of which two block types happen to be adjacent on a given page.** This is declared as `margin-bottom: 1rem` on `.col-page-header:has(h1)`/`hgroup:has(h1)`, `.col-page-actions`, and the sibling-combinator pair `.col-page-actions + .tabs, .tabs + .col-page-actions` — covering both orderings, since different pages put tabs before or after actions.

**When you find a zero/inconsistent gap between two of these blocks, the fix is never a one-off margin on that page's markup or a new page-specific selector — it's a gap in this shared rule set** (either a missing ordering of the sibling combinator, or a block type not yet covered). For example, both sibling orderings (`.col-page-actions + .tabs` and `.tabs + .col-page-actions`) are needed, and `.col-page-actions` needs spacing before whatever block follows it, not only `.tabs`. Before adding a new page in this stack shape, check whether its adjacency is already covered by an existing rule — if not, extend the shared rule, don't hardcode that page's instance.

### Table
```html
<div class="overflow-x-auto">
<table class="table">
  <thead><tr><th>Username</th><th>Role</th><th></th></tr></thead>
  <tbody>
    {{range .Members}}
    <tr>
      <td><code>{{.Username}}</code></td>
      <td><span class="col-role col-role-{{.RoleSlug}}">{{.RoleName}}</span></td>
      <td><!-- row actions --></td>
    </tr>
    {{end}}
  </tbody>
</table>
</div>
```
Every `<table>` carries `class="table"` wrapped in `<div class="overflow-x-auto">` — no exceptions, no `col-*` table shim. Basecoat's `.table` owns headers, padding, borders, hover, footer, caption (`collective.css` around the "Tables are pure Basecoat now" comment). If a data list has zero rows, don't render an empty table — use the **empty state** pattern instead (below).

### Diff card

A reusable, presentational **word-level diff view** (`services/web/templates/partials/diff_view.html`, `{{define "diff_view"}}`) — built for the Concierge's confirm-gated propose/confirm tools (#575, ADR-0171) but deliberately decoupled from that call site so any future feature needing to *show a diff* can reuse it directly. Removed words render `<mark class="diff-del">` (red, strikethrough), added words render `<mark class="diff-add">` (green tint) — reusing the existing `--destructive`/`--pico-color-green-500` tokens, no new colors invented. Two views, toggled via pure-Basecoat Tabs (`data-no-hash` since it's always nested inside another page, never the primary tab bar): **Inline** (default) — one unified line per field, diffcheck.io-style; **Side by side** — the Field/From/To table, each cell independently highlighted.

```html
{{template "diff_view" .DiffCard}}
```

The partial expects `.ID` (unique per instance — drives the tabs' DOM ids so multiple diff cards on one page don't collide), `.Title`, and `.Fields[].Name/.InlineHTML/.FromHTML/.ToHTML`. **All diffing and markdown rendering happens in Go, never in the template** — `services/web/diffview.go`'s `buildDiffCardField(name, from, to any)` dispatches on the field's runtime type: a `string` gets word-level diffing rendered through the same safe (non-`html.WithUnsafe()`) goldmark instance the `markdown` template func uses, via a Unicode-Private-Use-Area sentinel-protect-then-restore technique so the diff's own `<mark>` tags survive markdown conversion without loosening goldmark's escaping of any real raw HTML in the source; a `[]string`/`[]any` (e.g. a tags/skills list) gets item-level plain-escaped diffing instead. An unforeseen field type falls back to a safe, unhighlighted plain rendering rather than panicking. See `diffview.go`'s doc comment for the one documented limitation: a diff run that straddles a markdown block boundary (e.g. an entire deleted paragraph) can leave a `<mark>` split across two rendered blocks — browsers tolerate this by auto-closing at the boundary, so it degrades to a slightly-off highlight, never broken markup.

### Card
Two equivalent shapes appear; pick whichever matches the surrounding markup:
```html
<!-- bare <article> — classless base re-establishes this as a card (~139 usages) -->
<article>
  <header><strong>Collective agents</strong> · owned by the collective</header>
  ...
</article>

<!-- explicit .card wrapping a <section> -->
<div class="card">
<section>
  <h3 style="margin-top:0">Rename this store</h3>
  ...
</section>
</div>
```
`.col-panel` is a lighter-weight, borderless-header alternative for settings-style blocks (padding + border + radius, no `<header>` convention); add `.col-danger-zone` for a destructive-section left accent (withdraw agent, delete skill).

### Forms
```html
<form class="form" action="..." method="post">
  <div class="field">
    <label class="label" for="upload-title">Title (optional — defaults to the filename)</label>
    <input class="input" id="upload-title" type="text" name="title" maxlength="200">
  </div>
  <button type="submit" class="btn">Upload</button>
</form>
```
- `.form` on the `<form>`, `.field` wrapping each label+control pair, `.label` on every `<label>`, `.input` on every text-like `<input>`. This is literal Basecoat — no `col-*` form shim.
- **Add-entity panels/forms sit BELOW the list they add to, never above it.** The pattern is a collapsed `<details class="col-panel">` with a `+ Add a …` summary, after the list/empty-state card (Network's "+ Add a contact"/"+ Add an Associate" are the reference). Reading order is inventory first, action second; an add-panel above the list pushes the actual content down and breaks the convention every sibling page follows.
- Side-by-side fields (e.g. "Type" + "Display name") use Pico's `.grid` utility (equal columns), not a custom flex layout — it's retained deliberately for this one case.
- A fixed 2-up row (e.g. amount + currency) that must NOT be equal-width uses `.col-grid-2` instead of `.grid`.
- `<select>` is sized fit-content by Basecoat by default; `collective.css` widens it to match `.input` inside `.form`/`.field` — don't fight this by hand-sizing a `<select>` per-template.
- Checkboxes/radios are pure Basecoat (16px `appearance:none` box) — don't add custom checkbox CSS.
- Two distinct confirm-before-acting patterns coexist — pick by weight, matching existing precedent:
  - **Quick, single-field destroys** (delete a store item) use the native `confirm()` dialog on `onsubmit`:
    ```html
    <form class="form" action="…/delete" method="post"
          onsubmit="return confirm('Delete item «{{.Title}}»? …')">
      <button type="submit" class="btn-sm-destructive">{{icon "trash"}} Delete</button>
    </form>
    ```
  - **Anything that needs its own form fields, a longer explanation, or is a whole flow** (create agent, ask a question, start a review, withdraw an agent, delete a skill, manage an integration) uses Basecoat's `dialog` component — a native `<dialog>` opened via `showModal()`:
    ```html
    <button type="button" class="btn" onclick="document.getElementById('ask-question-dialog').showModal()">Ask</button>

    <dialog id="ask-question-dialog" class="dialog" aria-labelledby="ask-question-dialog-title">
      <div>
        <header><h2 id="ask-question-dialog-title">Ask a question</h2></header>
        <section><form class="form" ...>...</form></section>
        <footer>...</footer>
      </div>
    </dialog>
    ```
    See `agent_detail.html` (ask-question/start-review/consultancy/withdraw dialogs), `workspace.html` (create-agent-dialog), `skill_editor.html` (skill-delete-dialog), `partials/integrations.html` (per-adapter manage dialog). No JS library needed — `showModal()`/`close()` are the native `HTMLDialogElement` API; Basecoat only supplies the `.dialog` styling.

#### Dialogs: scroll & sizing is handled GLOBALLY — never patch one dialog

A long dialog (the email integration's Manage dialog: SMTP + From/Reply-To +
IMAP fields + Save, all in one `<section>`) can break in a way that's easy
to miss in review: the vendored Basecoat rule for `.dialog>*>section` sets
`flex:1` inside a `flex-direction:column` wrapper capped at
`max-height:calc(100% - 2rem)`, but never sets `overflow-y` or `min-height:0`.
A flex item's default min-height is its own content size, so a section taller
than the cap just **overflows silently past the dialog's edge** — later
fields and the submit button render off-screen with no scrollbar, no error,
nothing to click. The gap is in the vendored CSS that every
`.dialog>*>section` in the app shares, not in any one dialog.

**The fix lives once, in `collective.css`, and applies to every `.dialog`
automatically:**
```css
.dialog > * {
  max-height: min(calc(100% - 2rem), 34rem); /* bounded, not edge-to-edge */
}
.dialog > * > section {
  overflow-y: auto;
  min-height: 0; /* lets the flex item actually shrink so overflow can scroll it */
}
```
Because of this, **a new dialog needs zero extra markup or CSS to scroll
correctly** — just use the standard `<dialog class="dialog"><div><header>…
<section>…</section><footer>…</footer></div></dialog>` shape above and it
inherits both the bounded max-height and the internal scroll for free.

What this means for you, concretely:
- **Never add per-dialog `style="max-height:…"` / `overflow`/`overflow-y` overrides**, and never wrap a dialog's `<section>` content in an extra scrolling `<div>` "just to be safe" — the global rule already owns this. A local override duplicates the fix, drifts from it over time, and reintroduces exactly this bug the next time someone edits that one dialog without knowing about the override.
- **Before shipping any dialog with more than ~4 fields, or any field set that can grow (an optional/expandable section, a `<details>` block, a dynamically-added row) — actually open it and scroll**, don't just eyeball the markup. A `<details>` block like this dialog's "Inbound (IMAP) — optional" section is the classic trigger: collapsed it looks fine, expanded it can double the content height in an instant.
- **If a dialog looks like it's stuck / missing its submit button, check for a scrollbar in the `<section>` before assuming it's a data or JS bug.** One report can bundle a data bug (a field not round-tripping through the edit form) and this scroll bug. Don't let a backend bug's presence rule out a CSS bug in the same dialog, or vice versa — reproduce each symptom visually (open the dialog, expand every optional section, resize small) before deciding which layer it's in.

**Field spacing inside a dialog is also looser than a page form, on purpose.**
The base flow-spacing (`.field + .field` / `.form > * + *`, in the Forms
section below) is 1rem — fine for a page-level form with room to breathe, but
inside a dialog's narrower fixed-width column, a field whose `<label>` carries
a wrapping two-line `<small>` help note (common in dialogs — they're where
the per-adapter credential help text lives) eats into that 1rem and the
fields read as touching. `.dialog .form > * + *` / `.dialog .field + .field`
override to `1.5rem`, scoped to `.dialog` only — page forms (Settings, create
forms) keep the original 1rem, this isn't a global bump. **Don't hand-add
`margin-top` to an individual dialog field to fix crampedness** — if a
dialog still looks tight after this, the fix belongs in that one shared rule,
not a one-off inline style. And keep help text (`<small>` next to a
`<label>`) as short as it can be while staying complete — a note that wraps
to two lines is itself a spacing problem, not just a wording one.

### Buttons
Literal Basecoat classes, no size/variant reinvented in `col-*`:
`btn`, `btn-outline`, `btn-ghost`, `btn-destructive`, and the small variants `btn-sm`, `btn-sm-outline`, `btn-sm-ghost`, `btn-sm-destructive`. Use `btn-sm-*` for in-row/table actions, full-size `btn`/`btn-outline` for page-level and form-submit CTAs. Prefix every button label with the shared `icon` template func (see below) when the action has an obvious glyph (`plus`, `trash`, `download`, `send`…) — this is the established convention, not optional decoration.

**Emphasis rule — solid `btn`/`btn-sm` is reserved for the one primary action a screen is asking the user to take right now** (submit this form, create this record, the "+ New X" on a list page). Everything else — secondary/alternate actions, persistent chrome, utility menus that are always present regardless of page state (e.g. the "Start something ▾" dropdown-menu trigger, `partials/menus.html`) — uses `btn-outline`/`btn-sm-outline`, not solid. A solid button reads as "the thing this page wants you to do"; a persistent nav-level control competing with a page's actual primary CTA for that same visual weight is a bug, not a style choice, even if each individual instance looks fine in isolation. When adding or reviewing a button, ask "is this THE thing this screen wants done, or A thing you can do from here" — the former is solid, the latter is outline.

### Badge
`<span class="badge-secondary col-count">{{len .Agents}}</span>` — `badge-secondary` is by far the most common variant, almost always paired with `col-count` for the "N items" chip next to a heading or tab label (e.g. `Agents <span class="badge-secondary col-count">{{.AgentCount}}</span>`). Other variants in real use: bare `badge` (default), stock-Basecoat `badge-destructive`, and `badge-success` for a passed-check chip (e.g. `skill_editor.html`'s shield/eval results — `<span class="badge badge-success">PASS</span>` vs `<span class="badge-destructive">FAIL</span>`). **`badge-success` is a Collective addition, not stock Basecoat** — it's defined in `collective.css` (Basecoat itself only ships `-secondary`/`-destructive`/`-outline`/`-primary`). Match variant to semantics: `-secondary` for neutral counts, `-destructive` for failure/flagged states, `-success` for a passed check.

### Alert
```html
<div class="alert alert-destructive" role="alert">{{icon "error"}}<section><p>{{.Error}}</p></section></div>
<div class="alert alert-warning" role="note">{{icon "warning"}}<section><p>{{.}}</p></section></div>
<div class="alert alert-info" role="note">{{icon "info"}}<section>...</section></div>
```
Variant classes in use: `alert-destructive` (stock Basecoat), `alert-warning`/`alert-info` (**Collective additions, defined in `collective.css`** — Basecoat itself only ships `-destructive`). `role="alert"` for errors, `role="note"` for warnings/info (matches how a screen reader should announce each). Always lead with the matching icon (`error`/`warning`/`info`), then wrap the message in `<section>`.

### Tabs
```html
<div class="tabs w-full" id="admin-tabs">
<nav role="tablist" aria-label="Admin sections">
  <button type="button" role="tab" id="admin-tab-members" aria-controls="members" aria-selected="true" tabindex="0">Members</button>
  <button type="button" role="tab" id="admin-tab-agents" aria-controls="agents" aria-selected="false" tabindex="0">Agents <span class="badge-secondary col-count">{{.AgentCount}}</span></button>
</nav>
<div role="tabpanel" id="members" aria-labelledby="admin-tab-members" tabindex="-1">
  ...
</div>
<div role="tabpanel" id="agents" aria-labelledby="admin-tab-agents" tabindex="-1" hidden>
  ...
</div>
</div>
```
Pure Basecoat `role="tablist"`/`role="tab"`/`role="tabpanel"` wiring — Basecoat's JS owns activation, keyboard nav, and `aria-selected` toggling. Only the FIRST tab gets `aria-selected="true"` in the initial markup. Add `data-no-hash` on a nested/secondary `.tabs` block (e.g. a subtab inside a tab) so the outer tab-bar's URL-hash-sync JS leaves the inner one alone.

**Every non-first `[role="tabpanel"]` MUST carry a bare `hidden` attribute in the server-rendered markup.** Checked directly against the vendored JS (`basecoat-all.min.js`): the tabs init function only wires up click/keydown listeners — it never runs the activate step on load, so it never sets `hidden` on anything at init time; `hidden` is only toggled reactively on a subsequent click. Omit it on the initial non-default panel(s) and every panel renders simultaneously despite one tab visually looking "selected".

**There is only one tab pattern in this app.** Every tab-like control —
whether it switches a panel in-page or navigates to a new URL (a filter
link, a separate route styled as a sibling tab) — uses this literal
Basecoat markup. Basecoat's CSS is keyed purely off
`[role=tab][aria-selected=true]` inside `.tabs [role=tablist]` — not JS
state — so a navigating tab is simply an `<a role="tab" aria-selected="{{if
eq .Filter "x"}}true{{else}}false{{end}}" href="...">` inside the same
`.tabs`/`[role=tablist]` wrapper; you do not need Basecoat's JS panel-switch
wiring for it to render correctly, since the browser handles navigation via
`href`. **`.col-tab`, `.col-tabs`, `.col-stream-chip`, `.col-stream-chips`
are retired — do not use them in new code, and treat any remaining instance
as a bug, not a second style.**

**Link-tabs and button-tabs must be pixel-identical, and the one thing that
breaks it is classless-anchor styling.** Basecoat's selectors are
element-agnostic, so the only divergence path is a global `a`-rule leaking
into `<a role="tab">` (a prose-link rule such as `.col-main a:not([class])`
would add primary color + hover underline to link-tabs only, since buttons
can never match it). `collective.css` neutralizes it with
`.col-main .tabs [role="tablist"] a[role="tab"] { color: inherit;
text-decoration: none }`. If the two kinds ever look different again, the
cause is another anchor-only or button-only global rule — fix it at that
rule, never by styling one tab instance to match the other.

**Page hierarchy is always `<h1> → tabs → tab title`.** A tab bar (of
either kind above) must never render above the page's `<h1>`. If a page's
top-level identity and a tab-like sub-nav both need to be near the top,
the `<h1>` always comes first.

### Dropdown-menu
```html
<div class="dropdown-menu" id="col-usermenu">
  <button type="button" id="col-usermenu-trigger" aria-haspopup="menu" aria-controls="col-usermenu-menu" aria-expanded="false">…</button>
  <div id="col-usermenu-popover" data-popover data-align="end" aria-hidden="true">
    <div role="menu" id="col-usermenu-menu" aria-labelledby="col-usermenu-trigger">
      <a role="menuitem" href="/profile">Edit profile</a>
      <hr role="separator">
      <a role="menuitem" href="/logout">Log out</a>
    </div>
  </div>
</div>
```
Trigger button + `[data-popover] > [role=menu]`; vendored JS owns open/close, click-outside, Escape, and arrow-key nav. `data-align="end"` right-aligns the popover — Basecoat has no viewport collision detection, so pick `data-align` by hand based on the trigger's position (default left-aligns and will overflow a trigger near the right edge). For radio-style menu items (e.g. theme picker) use `role="menuitemradio"` buttons with a `data-*` value attribute the JS reads, not `<a>`.

### Toast
Never dispatch a toast directly from a template. The established bridge is: server sets a flash → `injectFlashes` (main.go) renders it into a hidden `#col-flashes` carrier in `base.html` → `static/js/flash-toast.js` turns each carrier into a `basecoat:toast` CustomEvent once `basecoat:initialized` fires, which Basecoat's toaster (`.toaster#toaster`) renders. To surface a new toast message from a handler, set the flash on the response — don't hand-write `dispatchEvent(new CustomEvent("basecoat:toast", ...))` in a template. `data-duration="-1"` on a flash means no auto-dismiss (used for errors that require a click to clear).

### Combobox
Opt-in, separately vendored (`basecoat-combobox.cdn.min.css`/`.min.js`), loaded only on pages that use it (`base.html`, `admin.html`). Use it for the `@mention`/binding-style typeahead pickers — this is also the ADR-0130-era "no UUIDs in the UI" affordance: pick-by-name, never a raw ID input.

Clearable single-value markup (this codebase's only shape — not the plain no-clear or chips variants basecoatui.com's demo shows):
```html
<div id="my-combobox" class="combobox">
  <div class="input-group">
    <input type="text" role="combobox" aria-autocomplete="list" aria-controls="my-listbox" aria-label="...">
    <button type="button" data-clear aria-label="Clear ...">…svg…</button>
  </div>
  <svg class="combobox-trigger-icon">…chevron…</svg>
  <div id="my-popover" data-popover aria-hidden="true">
    <div role="listbox" id="my-listbox" data-empty="No matches.">
      <div role="group" aria-label="...">{{range .Items}}<div role="option" data-value="{{.Value}}">{{.Label}}</div>{{end}}</div>
    </div>
  </div>
  <input type="hidden" name="field_name">
</div>
```
The `.input-group` wrapper is load-bearing, not decorative — omit it and the clear button falls out of flex flow and renders below the input instead of inside it (see `references/basecoat-upstream.md`'s Combobox section). Any combobox using this exact markup renders correctly with no workaround.

### Components Basecoat doesn't ship (#325)
No **progress**, **slider**, or **tooltip** component in the vendored build — checked against `basecoat.cdn.min.css`/`basecoat-all.min.js` directly, not assumed. The app currently uses none of the three (no progress bars, no range sliders; native browser `title=` attributes stand in for tooltips today). If a page genuinely needs one:
- **Progress** — no existing pattern to reuse; would be a hand-built `col-*` component (a long operation with real, incremental progress — plugin bundle build/install, provisioning, restore drill, big seed/migration — is the kind of case that'd justify it; don't build one speculatively).
- **Tooltip** — native `title=` works today; only replace it with a styled component if a specific page's UX genuinely needs more than the browser default gives (issue #325 called this "low value; only if it earns its keep" — don't reach for it by default).
- **Slider** — no current use case in the app; revisit if a bounded-range input appears (e.g. a markup/tax dial, a threshold).

### Pagination — numbered pager (#598, CONTRIBUTING.md's bounded/offset-list pattern)
No pagination component in the vendored build either, so this one's hand-built — but unlike Progress/Slider above, it's a real, reused widget, not a one-off. Only for **bounded, offset-based lists that emit `X-Total-Count`** (e.g. `/v1/admin/members`); a keyset firehose (notifications, forums, …) uses "Load more" instead (`templates/notifications.html`) — see CONTRIBUTING.md's "Web UI consumption pattern" for which shape a given endpoint gets.
- **Go**: `buildPager(r, basePath, total)` in `services/web/pager.go` — reads the request's own `?limit=`/`?offset=`, returns a `Pager{Links, PrevURL, NextURL}`. **Windowed**, not one button per page: first page, last page, and a small run around the current page, with `…` gaps between — so the control stays a fixed, small size no matter how large the collection grows (a naive "render every page number" pager would grow unboundedly on a large collective).
- **Template**: `{{template "pager" .YourPagerField}}` (`templates/partials/pager.html`, parsed into every page's template set like every other `partials/*.html` file — just call it, no include wiring needed). Renders nothing when the collection fits on one page.
- **CSS**: `.col-pager` (the `<nav>` wrapper — centered, wrapped, with `margin: 1rem 0 1.5rem` so trailing page text doesn't crowd the buttons) / `.col-pager-ellipsis` (the `…` gap). Current page renders as a plain `<span aria-current="page">`, not a link.
- Reference implementation: `handleAdmin`'s Members tab (`services/web/handlers_admin.go`, `AdminPage.MemberPager`). Any new bounded/offset list (a future Directory/Network page, once their backends emit totals) should call the same `buildPager` + `{{template "pager"}}` pair rather than hand-rolling another one.

## Icons

One inline lucide SVG per glyph, from a single Go template func `icon` (`services/web/main.go`, search `"icon": func(name string)`). Sized 16px; Basecoat's `.btn svg` rule resizes it inside buttons automatically. **Always add a new glyph to this map rather than inlining a one-off `<svg>` in a template** — one source per glyph keeps a given intent (delete=`trash`, add=`plus`, send=`send`…) visually identical everywhere. The self-hosted FontAwesome webfont is a subset with no regen path — this is exactly why icons are inline SVG, not an icon-font class.

## Collective-specific (`col-*`) conventions to reuse, not reinvent

| Class | Use for |
|---|---|
| `.col-page-actions` | The action cluster (search box, "+ New X" button) on a list/detail screen — as its own sibling row below the page's `<hgroup>`, see Page header above; also reused unchanged for subsection (h2/h3) headers further down a page |
| `.col-panel` / `.col-panel.col-danger-zone` | Settings-style bordered block; danger-zone variant adds a destructive left accent |
| `.col-panel-help` | Muted helper/description text under a panel heading |
| `.col-muted` (legacy: `.col-secondary`) | Muted secondary text — prefer `.col-muted` in new code |
| `.col-count` | Paired with `badge-secondary` for an "N items" count chip |
| `.col-role` / `.col-role-{slug}` | Role pill, colored by role slug |
| `.col-stream` / `.col-stream.is-nopers` | The Home/context activity-stream grid (own-grid-per-row so columns align without subgrid) |
| `.col-grid-2` | Fixed unequal 2-up field row (vs. Pico's `.grid` for equal columns) |
| `.col-pager` / `.col-pager-ellipsis` | Numbered pager for a bounded/offset list — see Pagination above; render via `{{template "pager" .}}`, don't hand-roll |
| `.empty` (with `<header><h3>…</h3></header>`) | Empty-state placeholder — see below |
| `.col-copyrow` | Read-only input + implicit copy affordance (e.g. invite link) |
| `.col-mddesc` | Wraps goldmark-rendered markdown description text; trims the outer `<p>` margin |

### Empty state
```html
<div class="card">
<section>
{{if .Agents}}
  <!-- table -->
{{else}}
  <section class="empty"><header><h3>No agents yet in this workspace.</h3></header></section>
{{end}}
</section>
</div>
```
Never render a table/list with zero rows and no empty-state message. Optionally add a `<p>` inside the `<header>` for a next-step hint (e.g. a link back or a suggestion of what to do next).

**The populated and empty branches of the same `{{if}}` share one `.card` wrapper — never just the empty one, never neither.** A bare `<table>`/list directly on the page background leaves a stray heading with no visual container once the list is empty and the table disappears. Wrap the whole `{{if}}...{{else}}...{{end}}` in one `.card>section`, exactly like `admin.html`'s Agents tab or `schedule.html`'s tabpanels — so switching between populated and empty never changes the page's silhouette.

**Exception — deliberately card-free list idioms.** A few surfaces use their own established, consistently-uncarded grid instead of the list-in-a-card pattern, and their empty states correctly match: the `.col-stream`/`.col-stream-row` activity-stream grid (`home.html`, `context.html`, `agent_context.html` — own-grid-per-row, ADR-0073), `collab.html`'s `.col-cd-*` collaboration detail sections, and `public_profile.html`'s `.col-discover-grid`/`.col-panel` cards (matching Discover's own public-facing look). Don't add `.card` wrapping to these — that would be the inconsistency, not the fix. When in doubt: does every *other* state of this same section (populated, loading, this one) already share a silhouette without `.card`? If yes, match that; if the populated state already uses `.card` (or per-item `<article class="card">` siblings) and only the empty branch doesn't, that's the bug.

## Dark mode

Basecoat themes via a `.dark` class on `<html>`, **not** `prefers-color-scheme` media queries. An inline head script in `base.html` sets `.dark` from system preference (or an explicit user toggle) before first paint, avoiding a flash. Never write a bare `@media (prefers-color-scheme: dark)` rule in `collective.css` for a Collective-authored style — key it off `.dark` (or better: use a `--foreground`/`--background`/etc. Basecoat token that already flips automatically) so it stays in sync with the toggle.

## Token bridge (why `--pico-*` variables still appear in the CSS)

`collective.css` opens with a block aliasing legacy `--pico-*` variable names (still referenced throughout the `col-*` rules) onto Basecoat tokens — `--pico-color → var(--foreground)`, `--pico-primary → var(--primary)`, etc. This is intentional debt-with-a-plan, not dead code: it let the ADR-0124 migration reskin the entire `col-*` layer from one place instead of rewriting every rule. When adding a **new** `col-*` rule, prefer the Basecoat token directly (`var(--foreground)`, `var(--border)`, `var(--primary)`…) over introducing a new `--pico-*` alias — the bridge exists for legacy rules, not as an ongoing pattern to extend.

## Quick decision guide

- **Need a component basecoatui.com/components/* already defines** (table, card, form, button, badge, alert, tabs, dropdown-menu, toast, combobox)? → Use its literal class(es) exactly as shown above. Don't shim it in `col-*`.
- **Want a progress bar, slider, or tooltip?** → Basecoat ships none of these — see "Components Basecoat doesn't ship (#325)" above before hand-rolling one.
- **Need layout/semantics Basecoat has no opinion on** (page header, activity stream, role pill, danger-zone accent, empty state)? → Reuse the matching `col-*` class from the table above before inventing a new one.
- **Need a confirm-before-destroy flow?** → `confirm()` on `onsubmit` for a quick single-action destroy; a `dialog` (native `<dialog>` + `showModal()`) for anything with its own fields or a longer flow.
- **Need to surface a message after an action?** → set a flash server-side; let `flash-toast.js` turn it into a toast. Don't hand-dispatch the event.
- **Need a new icon?** → add it to the `icon` func map in `main.go`; don't inline a one-off `<svg>`.
- **Writing new CSS?** → check `collective.css` first; it's one file and almost certainly already has the pattern, with a comment explaining the why. A new selector is a real, tracked cost — CI's `collective.css regrow check` (#429) fails if the file's selector count grows past its committed baseline (`tools/collective-css-selector-baseline.txt`) without a deliberate bump in the same PR.

See ADR-0124 for the full rationale and rollout history: `docs/architecture/adr/0124-adopt-basecoat-ui-component-look.md`. See `references/basecoat-upstream.md` for a snapshot of the *current* basecoatui.com docs (useful only for planning a future upgrade — it documents a newer attribute-based API this codebase does not use yet).
