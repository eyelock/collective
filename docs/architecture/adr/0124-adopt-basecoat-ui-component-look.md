# ADR-0124: Adopt Basecoat UI for a modern, build-free component look (replacing Pico)

**Status:** Accepted
**Implementation:** Implemented with this ADR — branch `feat/basecoat-dashboard-pilot`. PR 1 is the foundation + Dashboard showcase; subsequent screen-group PRs polish individual surfaces.
**Date:** 2026-06-22
**Supersedes:** ADR-0058 **in part** — the visual design system (Pico CSS v2 base + the hand-rolled `col-*` look) is replaced by Basecoat's shadcn/ui aesthetic. The `col-*` *class vocabulary* and markup are retained; only their styling changes.
**Relates:** the mobile responsive drawer (#294) — the shell/drawer it introduced is kept and restyled, not replaced.

## Context

The web UI is server-rendered Go `html/template` + HTMX, styled with **Pico CSS
v2** (classless base) plus a ~1,700-line hand-rolled `col-*` layer
(`collective.css`). Dogfooding 0.5 surfaced that the look is plain and dated and
the mobile experience was weak (the latter fixed in #294). We want a modern,
streamlined, "shadcn/ui"-quality look across the whole app.

The decisive constraint is unchanged: there is **no frontend build pipeline** —
assets are vendored static files embedded via `//go:embed`. So any framework must
be adoptable build-free (no npm/Tailwind/bundler). A survey (2026-06-22)
ranked **Basecoat UI** the top fit: a shadcn/ui-style component
library whose `basecoat.cdn.min.css` is **pre-compiled** (zero `@tailwind`
directives, no Tailwind runtime) and whose ~19 kB JS auto-initialises components
via a `MutationObserver` — so HTMX swaps "just work" with no re-init wiring.

A key finding gates the architecture: **Basecoat's CDN CSS includes a full
Tailwind Preflight reset** (universal reset + `body`/`button`/`h1`/`table`/`ul`
element resets). It therefore **cannot coexist with Pico** — the two resets fight
over every bare element. One base must own the reset.

## Decision

**Adopt Basecoat UI as the single CSS base, replacing Pico. Keep all existing
`col-*` markup; reskin it from the shared layer rather than rewriting 45
templates.**

### 1. Basecoat replaces Pico (one base, no dual paths)

`base.html` drops `pico.min.css` and loads `vendor/basecoat/basecoat.cdn.min.css`
plus `vendor/basecoat/basecoat-all.min.js` (both vendored, build-free, added to
`scripts/vendor-assets.sh`). No dual base layer (per the project's "no dual
paths" rule).

### 2. Token aliasing carries the whole `col-*` layer in one block

The `col-*` layer references ~21 `--pico-*` variables. Rather than rewrite every
rule, `collective.css` opens with a block that **aliases each `--pico-*` var to a
Basecoat token** (`--pico-color → var(--foreground)`,
`--pico-muted-border-color → var(--border)`,
`--pico-primary → var(--primary)`, …). The entire existing layer then adopts the
shadcn palette — and **dark mode for free**, because Basecoat's tokens flip under
the `.dark` class.

### 3. A small "classless base" replaces what Pico styled for free

Templates lean on classless styling for bare elements (184 `<input>`, 180
`<label>`, 54 `<table>`, 139 `<article>` cards, headings, lists, code, …).
Basecoat is class-based, so `collective.css` re-establishes a scoped classless
base for those elements, styled with Basecoat tokens — porting the subset of
Pico's behaviour the templates actually use (notably `<article>` → card).

### 4. Dark mode is driven by a `.dark` class

Basecoat themes via `.dark` on `<html>`, not `prefers-color-scheme`. A tiny
inline head script sets `.dark` from the user's system preference (and a future
explicit toggle), applied before first paint to avoid a flash.

### 5. Staged rollout

PR 1 lands the foundation (items 1–4) + the Dashboard as the showcase. The shared
layer means most screens move at once; remaining bespoke surfaces (forms,
admin/tables, detail pages, concierge drawer) are polished in follow-up
screen-group PRs, each independently reviewable and revertible.

## Consequences

- **One foundation change reskins most of the app** — the token-alias block is
  the lever; per-screen work shrinks to the bespoke layouts.
- **`col-*` markup and all wiring are untouched** — the drawer (#294), HTMX
  dropdowns, `colMenuToggle`, CRUD, and `@mention`/binding pickers keep working.
- **Pico is fully removed** — no second base to confuse future agents. The risk
  is bare elements the classless base misses; mitigated by the audit above and
  per-screen verification.
- **Bundle:** +137 kB CSS, +19 kB JS vendored (replaces ~80 kB Pico). Build-free.
- **ADR-0058 is superseded in part** — the type-scale tokens it introduced are
  retained; its Pico-based look is not.
