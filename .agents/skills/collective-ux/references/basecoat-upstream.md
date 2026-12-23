# Basecoat UI — upstream docs snapshot (for context, NOT current truth)

Fetched from basecoatui.com/components/* on 2026-07-08.

**Do not build against this file. It will produce broken markup in the running app.**
The vendored `services/web/static/vendor/basecoat/basecoat.cdn.min.css` /
`basecoat-all.min.js` are pinned to an **older Basecoat release** than what's
live on the site today, and the gap isn't cosmetic: grepping the vendored CSS
for every `[data-variant=...]`/`[data-size=...]` selector it defines shows they
are scoped *only* to `.sidebar nav>section` items (a sidebar-nav sub-component
this codebase doesn't use) — there is no `[data-variant=destructive]` rule for
`.btn`, `.badge`, `.alert`, or anything else this app actually builds with.
Writing `data-variant="destructive"` on a button today silently renders an
unstyled default button — no error, just wrong. What actually works is the
compound-class form the vendored CSS defines instead: `.btn-destructive`,
`.btn-lg-icon-outline`, `.badge-destructive`, `.alert-destructive`, etc. The
main `SKILL.md` documents that (real, working) API — read that first, always.
This file exists only so a future upgrade of the vendored assets has something
to diff against, and so nobody re-fetches these pages from scratch to answer
"what does Basecoat currently recommend."

Combobox's docs weren't spot-checked for the same drift but should be assumed
to have the same version gap as button/badge/alert until verified against the
vendored `basecoat-combobox.cdn.min.css`.

---

## Table (basecoatui.com/components/table/)

```html
<div class="table-container">
  <table class="table">
    <caption>...</caption>
    <thead>...</thead>
    <tbody>...</tbody>
    <tfoot>...</tfoot>
  </table>
</div>
```
- `.table-container` wraps for horizontal scroll (this codebase uses `.overflow-x-auto` instead — confirmed in `collective.css`, a Tailwind utility class doing the same job, not a version gap).
- `.font-medium` on primary column cells, `.text-end` for right-aligned/RTL-safe columns, `.inline-flex .gap-2` for action button groups.
- Docs warn: do not place popovers/dropdowns/selects/tooltips inside `.table-container` — overflow clipping.
- RTL: `dir="rtl"` on the container; use `text-end` not directional classes.

## Card (basecoatui.com/components/card/)

```html
<div class="card">
  <header><h2>Title</h2><p>Description</p><div class="card-action">...</div></header>
  <section>Content</section>
  <footer>...</footer>
</div>
```
- `data-size="sm"` for compact spacing.
- `<menu class="card-action">` variant for command lists in the header actions slot.
- Optional featured image before the header: `<img class="aspect-video w-full object-cover">`.
- No JS init required.

## Button (basecoatui.com/components/button/) — NEWER API, see warning above

```html
<button class="btn" data-variant="secondary" data-size="lg">Label</button>
```
- `data-variant`: `primary` (default/omit), `secondary`, `outline`, `ghost`, `link`, `destructive`.
- `data-size`: `xs`, `sm`, `default` (omit), `lg`, plus square icon sizes `icon-xs`/`icon-sm`/`icon`/`icon-lg`.
- Icon-only buttons need `aria-label`. Text+icon spacing via `data-icon="inline-start|inline-end"` on the SVG.
- `rounded-full`, `animate-spin` (loading), `disabled` utility classes.
- **This codebase's vendored CSS instead exposes this as compound classes**: `btn`, `btn-outline`, `btn-ghost`, `btn-destructive`, `btn-sm`, `btn-sm-outline`, `btn-sm-ghost`, `btn-sm-destructive`, plus `btn-lg-*` and `btn-icon-*`/`btn-lg-icon-*` families (confirmed via `grep -o '\.btn-[a-z-]*' basecoat.cdn.min.css`). Use those, not `data-variant`/`data-size`, until/unless the vendored assets are upgraded.

## Badge (basecoatui.com/components/badge/) — NEWER API, see warning above

```html
<span class="badge" data-variant="secondary">Secondary</span>
```
- `data-variant`: `default` (omit), `secondary`, `destructive`, `outline`, `ghost`.
- `data-icon="inline-start|inline-end"` for icon spacing; loading spinner SVG needs `aria-label="Loading"` + `role="status"`.
- Can be an `<a class="badge">` link.
- **Vendored equivalent in this codebase**: compound classes `badge`, `badge-secondary`, `badge-destructive`, `badge-success` (confirmed in templates — `badge-success` isn't in the live docs' variant list at all, so it may be a Collective-added style on top of Basecoat's base, not a stock variant. Check `collective.css` before assuming it's upstream.)

## Alert (basecoatui.com/components/alert/)

```html
<div class="alert" data-variant="destructive">
  <svg>...</svg>
  <h2>Title</h2>
  <section>Description</section>
  <footer>Actions</footer>
</div>
```
- Only `default` and `data-variant="destructive"` documented upstream.
- **This codebase uses compound classes** `alert`, `alert-destructive`, `alert-warning`, `alert-info` — `alert-warning`/`alert-info` aren't in the upstream variant list either; same caveat as `badge-success` above.
- No ARIA role specified upstream; this codebase adds `role="alert"` (errors) / `role="note"` (warning/info) itself — a Collective convention, not a Basecoat requirement.

## Tabs (basecoatui.com/components/tabs/)

```html
<div class="tabs">
  <nav role="tablist" aria-orientation="horizontal" data-variant="line">
    <button role="tab" id="..." aria-controls="..." aria-selected="true" tabindex="0">...</button>
  </nav>
  <div role="tabpanel" id="..." aria-labelledby="...">...</div>
</div>
```
- `aria-orientation="vertical"` for vertical tabs; `data-variant="line"` for line style.
- Inactive tabs: `tabindex="-1"`; disabled: `disabled` or `aria-disabled="true"`.
- JS API: `tabs.select(tab)`, `tabs.refresh()` (rescans after DOM changes — relevant for HTMX swaps).
- This matches what's vendored/used in this codebase closely; `data-no-hash` (used in `admin.html` to stop the outer tab-bar's hash-sync JS from claiming a nested tabs block) is a Collective-side JS convention layered on top, not documented upstream.

## Dropdown Menu (basecoatui.com/components/dropdown-menu/)

```html
<div class="dropdown-menu">
  <button aria-haspopup="menu" aria-controls="..." aria-expanded="false">Trigger</button>
  <div data-popover data-side="bottom" data-align="end" aria-hidden="true">
    <div role="menu">
      <a role="menuitem">Item</a>
      <hr role="separator">
      <button role="menuitemcheckbox" aria-checked="false">Toggle</button>
      <button role="menuitemradio" aria-checked="true">Option</button>
    </div>
  </div>
</div>
```
- `data-side`: `top|right|bottom|left|inline-start|inline-end`. `data-align`: `start|center|end`.
- `data-variant="destructive"` on an item for destructive styling.
- JS API: `dropdown.open()/close()/toggle()/refresh()`.
- Matches this codebase's usage closely (see `base.html`'s theme/user menus) — no drift noted here.

## Toast (basecoatui.com/components/toast/)

```html
<div id="toaster" class="toaster" data-align="end"></div>
```
```js
document.getElementById('toaster').toast({
  title: "Saved", description: "...", category: "success", duration: 3000,
});
```
- Individual toast: `<div class="toast" data-category="success|info|warning|error" data-duration="...">`, `role="status" aria-atomic="true"`.
- Server-rendered toast markup can be appended to `#toaster` directly (HTMX or DOM insert) instead of using the JS API.
- **This codebase's actual bridge**: `injectFlashes` (Go, `main.go`) renders hidden `#col-flashes` carriers → `static/js/flash-toast.js` dispatches a `basecoat:toast` CustomEvent per carrier once `basecoat:initialized` fires. This is a thin wrapper around the same underlying API, not a divergent one — see `SKILL.md`'s Toast section for the actual call path to use.

## Combobox (basecoatui.com/components/combobox/)

```html
<div class="combobox" data-auto-highlight="true">
  <input type="text" role="combobox" aria-autocomplete="list" aria-expanded="false" aria-controls="...">
  <div data-popover>
    <div role="listbox" data-empty="No results">
      <div role="option" data-value="...">Label</div>
    </div>
  </div>
  <input type="hidden" name="...">
</div>
```
- `data-format="object"` to serialize selection as an object; `data-filter="manual"` for app-driven filtering.
- `aria-multiselectable="true"` on the listbox for multi-select; hidden input holds a JSON array in that mode.
- Invalid state: `data-invalid="true"` on the parent field + `aria-invalid="true"` on the input.
- JS API: `change` event (`event.detail.value`/`.selected`), `combobox.setValue()/.clear()/.refresh()`.
- Requires its own script (`combobox.min.js`) alongside the base bundle — matches this codebase vendoring `basecoat-combobox.cdn.min.css`/`.min.js` separately.
- **Vendoring requirements** (`./scripts/vendor-assets.sh`):
  1. Tailwind's compiler scatters declarations for one selector across the file by property group, so the combobox CSS is extracted by a rule scanner that walks every top-level rule/at-rule and keeps any whose selector matches, not by slicing a contiguous block. If you bump `COMBOBOX_VERSION`, re-run the script and diff: a new selector shape upstream may need the `matches()` filter extended.
  2. The clearable single-value variant (`<div class="input-group"><input role=combobox>...<button data-clear>`) needs the generic `.input-group` rules, so `matches()` keeps `.input-group` selectors as well as "combobox" ones.
  3. Upstream hides the trigger chevron only for the chips variant, so `collective.css` (not the vendored file) has `.combobox:has(.input-group [data-clear]:not([hidden])) > .combobox-trigger-icon { display: none; }` to stop it colliding with the clear button.
  - A combobox built with the standard markup above (input-group + role=combobox + data-clear) needs nothing extra in its template.

## Dialog (basecoatui.com/components/dialog/)

```html
<button onclick="document.getElementById('d').showModal()" class="btn">Open</button>
<dialog id="d" class="dialog" aria-labelledby="d-title" aria-describedby="d-desc"
        onclick="if (event.target === this) this.close()">
  <div>
    <header><h2 id="d-title">Title</h2><p id="d-desc">Description</p></header>
    <section>Content</section>
    <footer><button onclick="this.closest('dialog').close()">Action</button></footer>
    <button class="btn" data-variant="ghost" data-size="icon-sm"
            onclick="this.closest('dialog').close()">Close</button>
  </div>
</dialog>
```
- Native `<dialog>` + `showModal()`/`close()` — no JS library required for the modal mechanics themselves; Basecoat only supplies `.dialog` styling.
- Click-outside-to-close via `onclick="if (event.target === this) this.close()"` on the `<dialog>` itself.
- This matches exactly how the codebase already uses it (see `partials/integrations.html`'s comment citing this same URL) — no drift noted for the mechanics; only the optional close-icon button's `data-variant`/`data-size` attributes fall under the same class-vs-attribute gap as Button above (this codebase would express that as `btn-icon-ghost` or similar, not `data-variant="ghost" data-size="icon-sm"`).
