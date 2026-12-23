#!/usr/bin/env bash
# Build the public docs site (GitHub Pages, .github/workflows/pages.yml) from docs/.
#
# It publishes exactly what the in-app Help site (/help/) serves, by the same two gates as
# services/web/helpdocs.go — keep the two in step:
#
#   1. Path allowlist: index.html, api-explorer.html, README.md, and guides/, tutorial/,
#      protocol/, concepts/. Everything else (architecture/, runbooks/,
#      feature-reference/, …) never ships.
#   2. Audience: every .md page must start with <!-- audience: user -->; anything else is
#      left out (fails closed).
#
# The navigation is the Help site's (_sidebar.help.md, _navbar.help.md), so it links only to
# pages that ship. Only git-tracked files are considered, so local scratch never leaks.
#
# Usage: tools/build-help-site.sh <out-dir>
set -euo pipefail

out=${1:?usage: $0 <out-dir>}
root=$(git rev-parse --show-toplevel)
docs="$root/docs"

rm -rf "$out"
mkdir -p "$out"

allowed() {
  case "$1" in
    index.html | api-explorer.html | README.md) return 0 ;;
    guides/* | tutorial/* | protocol/* | concepts/*) return 0 ;;
  esac
  return 1
}

audience() {
  sed -n '1s/^[[:space:]]*<!-- audience: \(.*\) -->[[:space:]]*$/\1/p' "$1"
}

shipped=0
skipped=0
while IFS= read -r f; do
  allowed "$f" || continue
  if [[ "$f" == *.md ]] && [[ "$(audience "$docs/$f")" != "user" ]]; then
    echo "skip (audience is not user): $f"
    skipped=$((skipped + 1))
    continue
  fi
  mkdir -p "$out/$(dirname "$f")"
  cp "$docs/$f" "$out/$f"
  shipped=$((shipped + 1))
done < <(git -C "$docs" ls-files)

# The Help navigation, at the names docsify loads. Its API Explorer link is written for the
# app's /help/ mount; on Pages the explorer sits beside index.html.
sed 's#"/help/api-explorer.html"#"api-explorer.html"#' "$docs/_sidebar.help.md" > "$out/_sidebar.md"
cp "$docs/_navbar.help.md" "$out/_navbar.md"

# The repository is private: drop docsify's GitHub corner link, which would 404 for readers.
sed -i.bak "/^[[:space:]]*repo: '/d" "$out/index.html" && rm "$out/index.html.bak"

# Serve files as-is (docsify's _sidebar.md / _navbar.md would otherwise be hidden by Jekyll).
touch "$out/.nojekyll"

[[ -f "$out/README.md" ]] || { echo "README.md missing from the build" >&2; exit 1; }
echo "built $out: $shipped files shipped, $skipped pages left out by audience"
