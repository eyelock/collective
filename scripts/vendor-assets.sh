#!/usr/bin/env bash
# Download vendored frontend assets into services/web/static/vendor/.
# Run once after cloning, and again whenever you want to update a dependency.
# Nothing in the HTML references external CDNs — all assets are served locally.

set -euo pipefail

VENDOR="$(cd "$(dirname "$0")/.." && pwd)/services/web/static/vendor"
mkdir -p "$VENDOR"

HTMX_VERSION="1.9.12"
EASYMDE_VERSION="2.18.0"
# Basecoat UI is the CSS base (ADR-0124, replaced Pico): pre-compiled, build-free.
BASECOAT_VERSION="0.3.11"
# The combobox component doesn't exist until basecoat-css@1.0.0 (base bundle
# above stays on 0.3.11 for now — a full bump touches every already-adopted
# component's markup/styling, out of scope for #329 slice 1). We vendor just
# the combobox JS + its compiled CSS rules from this newer release as separate
# files rather than bump BASECOAT_VERSION wholesale.
COMBOBOX_VERSION="1.0.1"

fetch() {
  local url="$1" dest="$2"
  echo "  → $dest"
  curl -fsSL "$url" -o "$VENDOR/$dest"
}

echo "Vendoring htmx $HTMX_VERSION..."
fetch "https://unpkg.com/htmx.org@${HTMX_VERSION}/dist/htmx.min.js" "htmx.min.js"

echo "Vendoring Basecoat $BASECOAT_VERSION..."
mkdir -p "$VENDOR/basecoat"
fetch "https://cdn.jsdelivr.net/npm/basecoat-css@${BASECOAT_VERSION}/dist/basecoat.cdn.min.css" "basecoat/basecoat.cdn.min.css"
fetch "https://cdn.jsdelivr.net/npm/basecoat-css@${BASECOAT_VERSION}/dist/js/all.min.js" "basecoat/basecoat-all.min.js"

echo "Vendoring Basecoat combobox component $COMBOBOX_VERSION..."
tmp_css="$(mktemp)"
curl -fsSL "https://cdn.jsdelivr.net/npm/basecoat-css@${COMBOBOX_VERSION}/dist/basecoat.cdn.min.css" -o "$tmp_css"
{
  echo "/* Basecoat combobox component CSS — extracted from basecoat-css@${COMBOBOX_VERSION}'s"
  echo " * precompiled dist/basecoat.cdn.min.css (see COMBOBOX_VERSION comment above)."
  echo " * Regenerate by re-running this script. */"
  python3 - "$tmp_css" <<'PYEOF'
import sys

# Tailwind's compiled output does NOT keep every rule for a given selector
# contiguous — declarations for the same selector (e.g. layout vs spacing vs
# dark-mode variants) land in separate, scattered rule blocks throughout the
# file. A single start/end substring slice (the original approach here)
# silently drops whichever blocks fall outside that window — which is how
# .combobox [role=option]'s padding/gap/border-radius rule (and several
# others: group headers, focus rings, dark-mode variants, icon sizing) went
# missing for months without anyone noticing (#518 follow-up). Scan every
# top-level rule/at-rule instead and keep any whose selector mentions
# "combobox", wherever in the file it lives.
def split_top_level_rules(css):
    i, n, out = 0, len(css), []
    while i < n:
        brace = css.find("{", i)
        if brace == -1:
            break
        head = css[i:brace]
        if head.strip().startswith("@"):
            depth, j = 1, brace + 1
            while j < n and depth > 0:
                if css[j] == "{":
                    depth += 1
                elif css[j] == "}":
                    depth -= 1
                j += 1
            out.append(("atrule", head, css[brace + 1:j - 1], css[i:j]))
            i = j
        else:
            end = css.find("}", brace)
            if end == -1:
                break
            out.append(("rule", head, css[brace + 1:end], css[i:end + 1]))
            i = end + 1
    return out

def matches(selector):
    # .input-group is a separate, generic Basecoat primitive that shipped
    # alongside/within the 1.0.1 combobox release — the combobox's own
    # markup wraps its <input>+clear-button in a bare (non-"combobox"-
    # prefixed) `.input-group` div, so a selector-text match on "combobox"
    # alone misses it entirely. Confirmed unused elsewhere in this repo and
    # absent from the pinned 0.3.11 base bundle, so pulling it in here is
    # safe — no other page relies on a different .input-group definition.
    return "combobox" in selector or ".input-group" in selector

css = open(sys.argv[1]).read()
kept = []
for kind, head, body, full in split_top_level_rules(css):
    if kind == "rule":
        if matches(head):
            kept.append(full)
    else:  # at-rule (e.g. @media) — keep only its matching nested rules
        nested_kept = [f for k2, h2, _, f in split_top_level_rules(body) if k2 == "rule" and matches(h2)]
        if nested_kept:
            kept.append(head + "{" + "".join(nested_kept) + "}")

sys.stdout.write("".join(kept))
sys.stdout.write("\n")
PYEOF
} > "$VENDOR/basecoat/basecoat-combobox.cdn.min.css"
rm -f "$tmp_css"
{
  echo "/* Basecoat combobox component JS — vendored from basecoat-css@${COMBOBOX_VERSION}'s"
  echo " * dist/js/combobox.min.js (see COMBOBOX_VERSION comment above). Self-registers via"
  echo " * window.basecoat.register(\"combobox\", ...) — same pattern as basecoat-all.min.js."
  echo " * PATCHED: the ${COMBOBOX_VERSION} core's register() accepts an options object"
  echo " * ({selector, init, refresh}), but the older core bundled in our pinned"
  echo " * basecoat-all.min.js (${BASECOAT_VERSION}) only accepts the positional form"
  echo " * (name, selector, init) — an object there silently corrupts the registry entry"
  echo " * and breaks every OTHER component's init on the page. The final register() call"
  echo " * below is rewritten to the positional form; refresh() is still reachable directly"
  echo " * as element.refresh() since combobox.js attaches it to the element itself. */"
  curl -fsSL "https://cdn.jsdelivr.net/npm/basecoat-css@${COMBOBOX_VERSION}/dist/js/combobox.min.js" \
    | sed 's/window\.basecoat&&window\.basecoat\.register("combobox",{selector:"\.combobox:not(\[data-combobox-initialized\])",init:A,refresh:m})/window.basecoat\&\&window.basecoat.register("combobox",".combobox:not([data-combobox-initialized])",A)/'
} > "$VENDOR/basecoat/basecoat-combobox.min.js"
if ! grep -q '\.register("combobox",".combobox' "$VENDOR/basecoat/basecoat-combobox.min.js"; then
  echo "  ! combobox.min.js register() patch did not match — upstream file shape changed, check manually" >&2
  exit 1
fi

echo "Vendoring EasyMDE $EASYMDE_VERSION..."
fetch "https://cdn.jsdelivr.net/npm/easymde@${EASYMDE_VERSION}/dist/easymde.min.css" "easymde.min.css"
fetch "https://cdn.jsdelivr.net/npm/easymde@${EASYMDE_VERSION}/dist/easymde.min.js" "easymde.min.js"

echo "Done. Commit the files in services/web/static/vendor/ to keep them reproducible."
